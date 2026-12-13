#!/var/ossec/framework/python/bin/python3
"""QDT RMM connector for the Wazuh manager.

Runs every minute (qdt-rmm-connector.timer). Talks outbound only:
  * new alerts from /var/ossec/logs/alerts/alerts.json (offset kept in the
    state file, so nothing is lost while the RMM is unreachable),
  * the agent inventory and groups from the local Wazuh API,
  * results of earlier commands,
and runs the commands the RMM hands back (group, restart, upgrade, delete).
The Wazuh API credentials never leave this host.

Config: /etc/qdt-rmm-connector/config.json (root, 0600), handed to the
unprivileged service through systemd LoadCredential ($CREDENTIALS_DIRECTORY)
  {"rmm_url": "https://api.example/wazuh/connector/sync/", "rmm_token": "…",
   "api_user": "qdt-rmm", "api_password": "…", "registration_host": "console.example"}
"""
import base64
import glob
import json
import os
import socket
import ssl
import sys
import urllib.parse
import urllib.request

VERSION = "1"
CONFIG = os.path.join(os.environ.get("CREDENTIALS_DIRECTORY", "/etc/qdt-rmm-connector"), "config.json")
STATE = "/var/lib/qdt-rmm-connector/state.json"
ALERTS = "/var/ossec/logs/alerts/alerts.json"
API = "https://127.0.0.1:55000"
BATCH = 500
MAX_BATCHES = 20

# ponytail: the local API uses Wazuh's self-signed certificate; it is reached
# over loopback only, so it is not verified. Pin api.crt if that ever changes.
LOCAL_TLS = ssl.create_default_context()
LOCAL_TLS.check_hostname = False
LOCAL_TLS.verify_mode = ssl.CERT_NONE
REMOTE_TLS = ssl.create_default_context()


def log(*parts):
    print(*parts, file=sys.stderr, flush=True)


def load(path, default):
    try:
        with open(path, encoding="utf-8") as fh:
            return json.load(fh)
    except FileNotFoundError:
        return default


def save_state(state):
    os.makedirs(os.path.dirname(STATE), mode=0o700, exist_ok=True)
    tmp = STATE + ".tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        json.dump(state, fh)
    os.replace(tmp, STATE)


class WazuhAPI:
    def __init__(self, user, password):
        self.user, self.password, self.token = user, password, None

    def call(self, method, path, body=None):
        if self.token is None:
            auth = base64.b64encode(f"{self.user}:{self.password}".encode()).decode()
            self.token = self._send("POST", "/security/user/authenticate", None, "Basic " + auth)["data"]["token"]
        return self._send(method, path, body, "Bearer " + self.token)

    def _send(self, method, path, body, authorization):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(API + path, data=data, method=method, headers={
            "Authorization": authorization, "Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=30, context=LOCAL_TLS) as res:
            return json.load(res)

    def items(self, path, select):
        out, offset = [], 0
        while True:
            sep = "&" if "?" in path else "?"
            page = self.call("GET", f"{path}{sep}limit=500&offset={offset}&select={select}")["data"]
            out.extend(page["affected_items"])
            offset += len(page["affected_items"])
            if not page["affected_items"] or offset >= page["total_affected_items"]:
                return out


def iso(value):
    # Wazuh reports "9999-12-31T23:59:59+00:00" for agents that never connected.
    if not value or value.startswith("9999"):
        return None
    return value.replace("+00:00", "Z")


def inventory(api):
    agents = []
    for a in api.items("/agents", "id,name,ip,status,version,os.name,os.version,group,lastKeepAlive,dateAdd"):
        os_info = a.get("os") or {}
        agents.append({
            "id": a["id"], "name": a.get("name", ""), "ip": a.get("ip", ""), "status": a.get("status", ""),
            "version": a.get("version", ""), "os": " ".join(filter(None, [os_info.get("name"), os_info.get("version")])),
            "groups": a.get("group") or [], "last_keepalive": iso(a.get("lastKeepAlive")), "registered_at": iso(a.get("dateAdd")),
        })
    groups = [{"name": g["name"], "agents": g.get("count", 0)} for g in api.items("/groups", "name,count")]
    version = api.call("GET", "/manager/info")["data"]["affected_items"][0]["version"]
    return agents, groups, version


def read_alerts(state, min_level):
    """Return (alerts, (inode, offset), more)."""
    try:
        st = os.stat(ALERTS)
    except FileNotFoundError:
        return [], (state.get("inode"), state.get("offset", 0)), False
    if state.get("inode") is None:  # first run: start now, no history import
        return [], (st.st_ino, st.st_size), False
    path, inode, offset = ALERTS, state["inode"], state.get("offset", 0)
    if inode != st.st_ino:
        # Rotated at midnight: alerts.json was a hard link to the day file.
        # Finish that file first, then continue with the new one from 0.
        path = next((p for p in glob.glob("/var/ossec/logs/alerts/*/*/ossec-alerts-*.json")
                     if os.stat(p).st_ino == inode), None)
        if path is None:
            log("rotated alert file gone, continuing with the new file")
            return [], (st.st_ino, 0), True
    alerts = []
    with open(path, "rb") as fh:
        fh.seek(offset)
        while len(alerts) < BATCH:
            line = fh.readline()
            if not line.endswith(b"\n"):
                break  # partial line still being written
            offset += len(line)
            try:
                alert = json.loads(line)
            except ValueError:
                continue
            if int(alert.get("rule", {}).get("level", 0)) >= min_level:
                alerts.append(alert)
    more = len(alerts) >= BATCH
    if path != ALERTS and not more:
        return alerts, (st.st_ino, 0), True
    return alerts, (inode, offset), more


def sync(cfg, payload):
    req = urllib.request.Request(cfg["rmm_url"], data=json.dumps(payload).encode(), method="POST", headers={
        "Authorization": "Bearer " + cfg["rmm_token"], "Content-Type": "application/json",
        "User-Agent": "qdt-rmm-connector/" + VERSION})
    with urllib.request.urlopen(req, timeout=60, context=REMOTE_TLS) as res:
        return json.load(res)


def run_command(api, cmd):
    agent, op, arg = cmd["agent"], cmd["op"], cmd.get("arg", "")
    if not agent.isdigit() or agent == "000":
        return False, "refused"
    q = urllib.parse.quote
    if op == "assign_group":
        if not api.call("GET", "/groups?groups_list=" + q(arg))["data"]["affected_items"]:
            api.call("POST", "/groups", {"group_id": arg})
        res = api.call("PUT", f"/agents/{agent}/group/{q(arg)}")
    elif op == "remove_group":
        res = api.call("DELETE", f"/agents/{agent}/group/{q(arg)}")
    elif op == "restart":
        res = api.call("PUT", f"/agents/{agent}/restart")
    elif op == "upgrade":
        res = api.call("PUT", f"/agents/upgrade?agents_list={agent}")
    elif op == "delete":
        res = api.call("DELETE", f"/agents?agents_list={agent}&status=all&older_than=0s")
    else:
        return False, "unknown command"
    failed = res.get("data", {}).get("failed_items") or []
    if failed:
        return False, json.dumps(failed[0].get("error", failed[0]))[:500]
    return True, str(res.get("message", "ok"))[:500]


def main():
    cfg = load(CONFIG, None)
    if not cfg:
        log("missing", CONFIG)
        return 2
    state = load(STATE, {})
    api = WazuhAPI(cfg["api_user"], cfg["api_password"])
    agents, groups, version = inventory(api)
    manager = {"name": socket.getfqdn(), "version": version, "registration_host": cfg.get("registration_host", "")}
    acks = state.get("acks", [])
    for batch in range(MAX_BATCHES):
        alerts, position, more = read_alerts(state, int(state.get("min_level", 7)))
        payload = {"connector_version": VERSION, "manager": manager, "alerts": alerts, "acks": acks}
        if batch == 0:
            payload.update(agents=agents, groups=groups)
        reply = sync(cfg, payload)
        acks = []
        for cmd in reply.get("commands", []):
            try:
                ok, result = run_command(api, cmd)
            except Exception as exc:  # every failure goes back to the RMM
                ok, result = False, f"{type(exc).__name__}: {exc}"[:500]
            acks.append({"id": cmd["id"], "ok": ok, "result": result})
        state.update(inode=position[0], offset=position[1], min_level=reply.get("min_level", 7), acks=acks)
        save_state(state)
        if not more and not acks:
            return 0
    if acks:
        sync(cfg, {"connector_version": VERSION, "manager": manager, "alerts": [], "acks": acks})
        state["acks"] = []
        save_state(state)
    return 0


if __name__ == "__main__":
    sys.exit(main())
