#!/usr/bin/env python3
"""EE reporting CRUD/assets/import-export contracts against the real Django views.

Standalone runner (does not modify compare_django.py): it reuses compare_django's
isolated-schema harness by substituting this module for its report-delivery hook.

    ../tacticalrmm/.venv/bin/python tools/compare_ee_reporting.py \
      --dsn postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test \
      --go-binary /tmp/tacticalrmm-go-api
"""
import hashlib
import json
import os
import shutil
import sys
import tempfile
from pathlib import Path

ASSETS = tempfile.mkdtemp(prefix="ee-reporting-contract-")
NOW = "current timestamp"


def run(seed, go_request, snapshot):
    from accounts.models import Role
    from core.models import Schedule
    from django.db import connection
    from django.test.utils import override_settings
    from ee.reporting import storage
    from ee.reporting.models import (ReportAsset, ReportDataQuery, ReportHistory, ReportHTMLTemplate,
                                     ReportSchedule, ReportTemplate)
    from rest_framework.test import APIClient

    # Point Django's storage singleton at the directory the Go API was given.
    fs = storage.report_assets_fs
    fs._location, fs._base_url = ASSETS, "https://rmm.example/reporting/assets/"
    for attr in ("base_location", "location", "base_url"):
        fs.__dict__.pop(attr, None)
    models = [ReportHistory, ReportSchedule, ReportTemplate, ReportHTMLTemplate, ReportDataQuery, ReportAsset]

    def setup(scope):
        for model in models:
            model.objects.all().delete()
        Schedule.objects.all().delete()
        shutil.rmtree(ASSETS)
        os.makedirs(os.path.join(ASSETS, "imgs"))
        Path(ASSETS, "imgs", "a b.png").write_bytes(b"png")
        Path(ASSETS, "loose.txt").write_bytes(b"txt")
        seed()
        Role.objects.filter(pk=1).update(can_view_reports=scope != "denied", can_manage_reports=scope == "manager")
        Schedule.objects.bulk_create([Schedule(id=61, name="Daily", run_time="08:00", schedule_type="daily", monthly_type="days")])
        ReportHTMLTemplate.objects.bulk_create([ReportHTMLTemplate(id=61, name="Base", html="<html>{{ css }}</html>")])
        ReportTemplate.objects.bulk_create([
            ReportTemplate(id=61, name="Agents", template_md="# x asset://11111111-1111-4111-8111-111111111111",
                           template_html_id=61, depends_on=["agent"], template_variables="a: 1"),
            ReportTemplate(id=62, name="Plain", template_md="text", type="plaintext"),
        ])
        ReportDataQuery.objects.bulk_create([ReportDataQuery(id=61, name="agents", json_query={"model": "agent", "limit": 5})])
        ReportSchedule.objects.bulk_create([ReportSchedule(id=61, name="Weekly", report_template_id=61, schedule_id=61,
                                                           email_recipients=["a@example.com"], email_settings={"subject": "s"})])
        ReportHistory.objects.bulk_create([ReportHistory(id=61, report_template_id=61, run_by="admin",
                                                         report_data='<img src="asset://11111111-1111-4111-8111-111111111111">')])
        ReportHistory.objects.filter(pk=61).update(date_created="2024-01-02T03:04:05.123400Z")
        ReportAsset.objects.bulk_create([ReportAsset(id="11111111-1111-4111-8111-111111111111", file="imgs/a b.png")])
        with connection.cursor() as cursor:
            for table in ("reporttemplate", "reporthtmltemplate", "reportdataquery", "reportschedule", "reporthistory"):
                cursor.execute(f"SELECT setval(pg_get_serial_sequence('reporting_{table}','id'),1000)")

    def norm(value):
        if isinstance(value, dict):
            return {k: (NOW if k in ("created_time", "modified_time") and v is not None else norm(v)) for k, v in value.items()}
        if isinstance(value, list):
            items = [norm(v) for v in value]
            return sorted(items, key=lambda v: json.dumps(v, sort_keys=True, default=str))
        return value

    def files():
        out = []
        for dirpath, dirs, names in os.walk(ASSETS):
            rel = os.path.relpath(dirpath, ASSETS)
            out += [os.path.join(rel, d) + "/" for d in dirs] + [os.path.join(rel, n) for n in names]
        return sorted(out)

    def state():
        return norm({m.__name__: list(m.objects.order_by("pk").values()) for m in models} | {"files": files()})

    template = {"name": "New", "template_md": "# hi", "template_html": 61, "depends_on": ["client", "site"]}
    schedule = {"name": "Daily mail", "report_template": 61, "schedule": 61, "email_recipients": ["x@example.com"],
                "format": "pdf", "email_settings": {"body": "b"}, "dependencies": {"client": 1}}
    exported = {"base_template": {"name": "Imported base", "html": "<b/>"},
                "template": {"name": "Imported", "template_md": "md", "template_css": None, "type": "html",
                             "depends_on": [], "template_variables": ""}, "assets": []}
    cases = [
        ("GET", "/reporting/templates/", None),
        ("GET", "/reporting/templates/?dependsOn[]=agent", None),
        ("GET", "/reporting/templates/?dependsOn[]=site", None),
        ("HEAD", "/reporting/templates/", None),
        ("GET", "/reporting/templates/61/", None),
        ("GET", "/reporting/templates/999/", None),
        ("POST", "/reporting/templates/", template),
        ("POST", "/reporting/templates/", {**template, "name": " Agents ", "template_html": 999, "type": "pdf"}),
        ("POST", "/reporting/templates/", {"depends_on": ["x" * 21, None], "template_md": "  "}),
        ("POST", "/reporting/templates/", {**template, "created_by": "someone", "template_css": None}),
        ("PUT", "/reporting/templates/61/", {"name": "Renamed", "template_html": None}),
        ("PUT", "/reporting/templates/61/", {"name": "Plain"}),
        ("PUT", "/reporting/templates/61/", {}),
        ("DELETE", "/reporting/templates/61/", None),
        ("DELETE", "/reporting/templates/999/", None),
        ("GET", "/reporting/htmltemplates/", None),
        ("POST", "/reporting/htmltemplates/", {"name": "Second", "html": "<p/>"}),
        ("POST", "/reporting/htmltemplates/", {"name": "Base"}),
        ("PUT", "/reporting/htmltemplates/61/", {"html": "<div/>"}),
        ("DELETE", "/reporting/htmltemplates/61/", None),
        ("GET", "/reporting/dataqueries/", None),
        ("POST", "/reporting/dataqueries/", {"name": "sites", "json_query": {"model": "site"}}),
        ("POST", "/reporting/dataqueries/", {"name": "x" * 51, "json_query": None}),
        ("PUT", "/reporting/dataqueries/61/", {"json_query": [1, "two"]}),
        ("DELETE", "/reporting/dataqueries/61/", None),
        ("GET", "/reporting/schedules/", None),
        ("GET", "/reporting/schedules/61/", None),
        ("POST", "/reporting/schedules/", schedule),
        ("POST", "/reporting/schedules/", {**schedule, "email_recipients": ["bad", ""], "schedule": 999, "format": "doc"}),
        ("POST", "/reporting/schedules/", {"name": "x"}),
        ("PUT", "/reporting/schedules/61/", {"enabled": False, "timezone": "Europe/Berlin"}),
        ("PUT", "/reporting/schedules/61/", {"name": "Weekly"}),
        ("DELETE", "/reporting/schedules/61/", None),
        ("GET", "/reporting/history/", None),
        ("DELETE", "/reporting/history/61/", None),
        ("POST", "/reporting/history/61/run/", {"format": "html"}),
        ("POST", "/reporting/history/61/run/", {"format": "docx"}),
        ("POST", "/reporting/history/999/run/", {"format": "html"}),
        ("POST", "/reporting/templates/62/export/", {}),
        ("POST", "/reporting/templates/import/", {"template": json.dumps(exported)}),
        ("POST", "/reporting/templates/import/", {"template": json.dumps({**exported, "base_template": {"name": "x"}})}),
        ("POST", "/reporting/templates/import/", {"template": json.dumps({"template": {"name": "Plain", "template_md": "z"}}), "overwrite": True}),
        ("POST", "/reporting/templates/import/", {"template": json.dumps({"template": {"template_md": "z"}})}),
        ("POST", "/reporting/templates/import/", {}),
        ("POST", "/reporting/templates/shared/", {"templates": []}),
        ("POST", "/reporting/templates/shared/", {"templates": [{"url": "https://evil.example/x.json"}]}),
        ("GET", "/reporting/assets/", None),
        ("GET", "/reporting/assets/?path=imgs", None),
        ("GET", "/reporting/assets/?path=missing", None),
        ("GET", "/reporting/assets/all/", None),
        ("GET", "/reporting/assets/all/?onlyFolders=true", None),
        ("POST", "/reporting/assets/newfolder/", {"path": "/docs"}),
        ("POST", "/reporting/assets/newfolder/", {"path": "a/../../x"}),
        ("POST", "/reporting/assets/newfolder/", {}),
        ("PUT", "/reporting/assets/rename/", {"path": "imgs/a b.png", "newName": "logo.png"}),
        ("PUT", "/reporting/assets/rename/", {"path": "missing"}),
        ("POST", "/reporting/assets/delete/", {"paths": ["imgs/a b.png", "loose.txt", "nothing.txt"]}),
        ("POST", "/reporting/assets/delete/", {"paths": ["imgs"]}),
        ("POST", "/reporting/assets/delete/", {"paths": "imgs"}),
        ("GET", "/reporting/assets/imgs/a%20b.png?id=11111111-1111-1111-1111-111111111111", None),
        ("GET", "/reporting/assets/imgs/other.png?id=11111111-1111-4111-8111-111111111111", None),
        ("GET", "/reporting/assets/imgs/a.png?id=nope", None),
    ]
    count = 0
    for scope, user in [("manager", 1), ("manager", 2), ("viewer", 2), ("denied", 2)]:
        for method, path, body in cases:
            setup(scope)
            client = APIClient(raise_request_exception=False)
            token = hashlib.sha256(f"contract-user-{user}".encode()).hexdigest()
            client.credentials(HTTP_AUTHORIZATION="Token " + token)
            with override_settings(REPORTING_BASE_URL="https://rmm.example"):
                response = client.generic(method, path, json.dumps(body) if body is not None else "",
                                          content_type="application/json")
            try:
                payload = json.loads(response.content) if response.content else None
            except ValueError:
                payload = "<non-json>"
            expected = (response.status_code, norm(payload) if response.status_code < 500 else None)
            expected_state, expected_base = state(), snapshot()
            setup(scope)
            status, data = go_request(method, path, body, user_id=user, headers={
                "Authorization": "Token " + token, "Host": "rmm.example"})
            actual = (status, norm(data) if status < 500 else None)
            assert actual == expected, (scope, user, method, path, body, expected, actual)
            assert state() == expected_state, (scope, method, path, expected_state, state())
            assert snapshot() == expected_base, ("audit/base state differs", method, path)
            count += 1
    print(f"EE reporting contracts: {count} Django response/state comparisons passed")
    for model in models:
        model.objects.all().delete()
    seed()


def main():
    # compare_django passes os.environ to the Go binary and calls
    # compare_report_deliveries.run(seed, go_request, snapshot) for this flag.
    os.environ["REPORTING_ASSETS_BASE_PATH"] = ASSETS
    os.environ["REPORTING_BASE_URL"] = "https://rmm.example"
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    import types
    sys.modules["compare_report_deliveries"] = types.SimpleNamespace(run=run)
    import compare_django
    sys.argv = [sys.argv[0], *sys.argv[1:], "--report-deliveries-only"]
    try:
        compare_django.main()
    finally:
        shutil.rmtree(ASSETS, ignore_errors=True)


if __name__ == "__main__":
    main()
