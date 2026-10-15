#!/usr/bin/env python3
"""List Django URL paths and methods that have no registered Go route.

Methods come from APIView handlers and @api_view decorators; DRF routers,
inherited handlers and behavior parity are not compared.
Refresh the Django side first with `python3 tools/inventory.py`.
"""

import json
import re
import subprocess
import sys
from pathlib import Path

GO = Path(__file__).resolve().parents[1]
PREFIX = {
    "clients": "clients/", "agents": "agents/", "checks": "checks/", "services": "services/",
    "winupdate": "winupdate/", "qdt_reports": "qdt_reports/", "qdt_inventory": "qdt_inventory/",
    "qdt_snmp": "qdt_snmp/", "software": "software/", "core": "core/", "automation": "automation/",
    "autotasks": "tasks/", "logs": "logs/", "scripts": "scripts/", "alerts": "alerts/",
    "accounts": "accounts/", "apiv3": "api/v3/", "apiv4": "api/v4/", "ee/reporting": "reporting/",
    "ee/sso": "accounts/", "beta/v1": "beta/v1/", "tacticalrmm": "",
}
# Deliberately not ported.
IGNORED = {"/settings.ADMIN_URL/"}


def norm(path):
    path = re.sub(r"<[^>]+>|:[A-Za-z_]+(<[^>]*>)?\??|\*", "X", path)
    return ("/" + path.strip("/") + "/").replace("//", "/")


def handler_methods(inventory):
    methods = {}
    for h in inventory["handlers"]:
        found = set(h.get("methods") or [])
        for dec in h.get("decorators", []):
            if dec.startswith("api_view("):
                found |= set(re.findall(r"'([A-Z]+)'", dec))
        methods[(h["source"].rsplit("/", 1)[0], h["name"])] = found
    return methods


def django_routes():
    inventory = json.loads((GO / "contracts" / "inventory.json").read_text())
    methods = handler_methods(inventory)
    routes = set()
    for r in inventory["routes"]:
        source = r["source"].rsplit("/urls.py", 1)[0]
        if source not in PREFIX or "route" not in r or "include(" in r.get("target", ""):
            continue
        path = re.sub(r"\$?['\"]$", "", re.sub(r"^r?['\"]\^?", "", r["route"]))
        target = r.get("target", "")
        name = re.sub(r"\.as_view\(.*$|\.as_api_view\(.*$", "", target).rsplit(".", 1)[-1]
        for method in sorted(methods.get((source, name), set())) or ["*"]:
            routes.add((method, norm(PREFIX[source] + path), target))
    return routes


def go_routes():
    out = subprocess.run(["go", "run", "./tools/routedump"], cwd=GO, check=True,
                         capture_output=True, text=True).stdout
    routes = set()
    for line in out.splitlines():
        if line.strip():
            method, path = line.split(None, 1)
            routes.add((method, norm(path)))
    return routes


def main():
    django, go = django_routes(), go_routes()
    go_paths = {path for _, path in go}
    missing = sorted(
        r for r in django
        if r[1] not in IGNORED
        and (r[1] not in go_paths if r[0] == "*" else (r[0], r[1]) not in go)
    )
    for method, path, target in missing:
        print(f"{method:6} {path}  {target}")
    print(f"{len(django) - len(missing)}/{len(django)} Django routes covered, {len(missing)} missing",
          file=sys.stderr)


if __name__ == "__main__":
    main()
