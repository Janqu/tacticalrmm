#!/usr/bin/env python3
"""Run actual Linux ARM64 agent in isolated Docker; leaves a labeled test device."""
import datetime
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import tempfile
import time
import urllib.request

ROOT = Path(__file__).resolve().parents[3]
BASE = "http://localhost:8088"


def request(method, path, token=None, payload=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Token " + token
    req = urllib.request.Request(BASE + path, data=None if payload is None else json.dumps(payload).encode(), headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=12) as response:
        return json.load(response)


def docker(*args, check=True):
    return subprocess.run(["rtk", "proxy", "docker", *args], capture_output=True, text=True, check=check)


def check_cycle(container, agent_pk):
    """Exercise the real agent against one disposable disk check (no notifications)."""
    assert isinstance(agent_pk, int) and agent_pk > 0
    def sql(query):
        return subprocess.run(
            ["rtk", "proxy", "docker", "compose", "exec", "-T", "db", "psql", "-U", "postgres", "-d", "qdt_rmm", "-At", "-v", "ON_ERROR_STOP=1", "-c", query],
            cwd=ROOT, capture_output=True, text=True, check=True,
        ).stdout.strip()
    check_id = int(sql(f"""INSERT INTO checks_check
        (agent_id,name,check_type,disk,overridden_by_policy,email_alert,text_alert,dashboard_alert,
        fails_b4_alert,run_interval,alert_severity,error_threshold,warning_threshold,
        pass_if_svc_not_exist,event_id_is_wildcard,managed_by_policy)
        VALUES ({agent_pk},'QDT disposable disk check','diskspace','/',false,false,false,true,
        1,3600,'error',100,100,false,false,false) RETURNING id""").splitlines()[0])
    try:
        for expected in ["failing", "passing"]:
            if expected == "passing":
                sql(f"UPDATE checks_check SET error_threshold=0,warning_threshold=0 WHERE id={check_id}")
            docker("exec", container, "/opt/tacticalagent/tacticalagent", "-m", "runchecks", "-logto", "stdout")
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline:
                status = sql(f"SELECT status FROM checks_checkresult WHERE agent_id={agent_pk} AND assigned_check_id={check_id}")
                if status == expected:
                    break
                time.sleep(1)
            assert status == expected, f"disk check did not become {expected}"
            open_alerts = int(sql(f"SELECT count(*) FROM alerts_alert WHERE agent_id={agent_pk} AND assigned_check_id={check_id} AND NOT resolved"))
            assert open_alerts == (1 if expected == "failing" else 0), "dashboard alert transition failed"
            print(f"PASS real disk check {expected} and dashboard alert transition", flush=True)
        assert int(sql(f"SELECT count(*) FROM checks_checkhistory WHERE check_id={check_id}")) >= 2
        print("PASS check history persisted", flush=True)
    finally:
        sql(f"BEGIN; DELETE FROM alerts_alert WHERE assigned_check_id={check_id}; DELETE FROM checks_checkresult WHERE assigned_check_id={check_id}; DELETE FROM checks_checkhistory WHERE check_id={check_id}; DELETE FROM checks_check WHERE id={check_id}; COMMIT;")


def main():
    env = dict(line.split("=", 1) for line in (ROOT / ".env").read_text().splitlines() if "=" in line and not line.startswith("#"))
    token = request("POST", "/api/v2/checkcreds/", payload={"username": env["ROOT_USER"].strip("\"'"), "password": env["BOOTSTRAP_ADMIN_PASSWORD"].strip("\"'")})["token"]
    print("PASS dashboard login", flush=True)
    installer = request("POST", "/api/agents/installer/", token, {"installMethod": "manual", "client": 1, "site": 1, "expires": 1, "agenttype": "workstation", "plat": "linux", "goarch": "arm64"})
    scoped = re.search(r"-auth (qdti1\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)", installer["cmd"]).group(1)
    request("POST", "/api/v3/installer/", scoped, {"version": "2.11.0"})
    agent_id = "qdt-container-smoke-" + secrets.token_hex(12)
    hostname = "QDT-CONTAINER-TEST-" + datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%d-%H%M%S")
    agent = request("POST", "/api/v3/newagent/", scoped, {"agent_id": agent_id, "hostname": hostname, "site": 1, "monitoring_type": "workstation", "plat": "linux", "goarch": "arm64", "description": "Temporary isolated Docker agent smoke test. Container removed after verification."})
    print("PASS scoped installer and agent registration", flush=True)
    name = "qdt-agent-smoke-" + secrets.token_hex(5)
    with tempfile.TemporaryDirectory(prefix="qdt-agent-smoke-") as directory:
        config = Path(directory) / "tacticalagent"
        descriptor = os.open(config, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(descriptor, "w") as stream:
            json.dump({"baseurl": "http://web", "apiurl": "web", "agentid": agent_id, "token": agent["token"], "agentpk": str(agent["pk"])}, stream)
        binary = ROOT / "docker/qdt-rmm/artifacts/qdt-rmm-agent-linux-arm64"
        started = datetime.datetime.now(datetime.timezone.utc)
        try:
            docker("run", "-d", "--name", name, "--network", "qdt-rmm_default", "--cap-drop=ALL", "--security-opt=no-new-privileges", "-v", str(binary) + ":/opt/tacticalagent/tacticalagent:ro", "-v", str(config) + ":/etc/tacticalagent:ro", "alpine:3.23", "/opt/tacticalagent/tacticalagent", "-m", "svc", "-logto", "stdout")
            print("PASS actual agent started in isolated container", flush=True)
            ping_ok = inventory_ok = False
            deadline = time.monotonic() + 50
            while time.monotonic() < deadline:
                if not ping_ok:
                    ping = request("GET", "/api/agents/" + agent_id + "/ping/", token)
                    ping_ok = ping.get("status") == "online"
                    if ping_ok:
                        print("PASS actual agent NATS ping/pong", flush=True)
                rows = request("GET", "/api/agents/?client=1", token)
                row = next((r for r in rows if r.get("agent_id") == agent_id), {})
                last_seen = row.get("last_seen")
                seen = datetime.datetime.fromisoformat(last_seen.replace("Z", "+00:00")) if last_seen else started - datetime.timedelta(days=1)
                inventory_ok = row.get("version") == "2.11.0" and bool(row.get("operating_system")) and seen >= started - datetime.timedelta(seconds=1)
                if ping_ok and inventory_ok:
                    print("PASS dashboard receives agent version, OS and last_seen", flush=True)
                    if os.environ.get("QDT_CHECK_SMOKE") == "1":
                        check_cycle(name, agent["pk"])
                    return
                time.sleep(2)
            logs = docker("logs", "--tail=30", name, check=False)
            safe = logs.stdout + logs.stderr
            for value in [token, scoped, agent["token"], env["BOOTSTRAP_ADMIN_PASSWORD"]]:
                safe = safe.replace(value, "[REDACTED]")
            print(safe)
            raise RuntimeError("actual agent ping/inventory did not complete")
        finally:
            docker("rm", "-f", name, check=False)
            print("CLEANUP temporary container and secret config removed", flush=True)


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        print("FAIL", type(error).__name__, str(error))
        raise SystemExit(1)
