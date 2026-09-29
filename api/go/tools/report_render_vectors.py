"""Verify Go HTML rendering against the actual Python report renderer."""
import argparse
import ast
import copy
import hashlib
import json
from datetime import datetime
from html import escape
from pathlib import Path

root = Path(__file__).resolve().parents[1]
source = root.parent / "tacticalrmm/qdt_reports/tasks.py"
tree = ast.parse(source.read_text())
function = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "render_report")
namespace = {"escape": escape}
exec(compile(ast.Module(body=[function], type_ignores=[]), str(source), "exec"), namespace)

hostile = '<script>alert("x")</script> & \' ü'
report = {
    "client": {"name": hostile}, "generated_at": "2026-09-24T12:34:56.123400+00:00",
    "site_scope": [{"name": "Berlin"}, {"name": hostile}],
    "summary": dict(total_agents=3, online=1, offline=1, overdue=1, patches_pending=4,
                    patches_missing=5, patches_installed_recently=6, checks_failing=7,
                    open_alerts=8, needs_reboot=1),
    "agents": [dict(hostname=hostile, site="Berlin", status=status, operating_system=None,
                    monitoring_type="server", patches=dict(pending=1, missing=2, installed_recently=3),
                    checks=dict(failing=failing), open_alerts=alerts, needs_reboot=reboot)
               for status, failing, alerts, reboot in [
                   ("online", 0, 0, False), ("offline", 0, 0, False), ("overdue", 0, 0, True),
                   ("online", 1, 0, False), ("online", 0, 1, False)]],
    "alerts": [dict(hostname=hostile, severity="error", message=message, alert_time="2026-09-24T12:00:00Z")
               for message in [hostile, None]], "alerts_truncated": True,
}
sections = ["summary", "recommendations", "agents", "alerts"]
vectors = []

def add(label, config, data):
    reference = copy.deepcopy(data)
    reference["generated_at"] = datetime.fromisoformat(reference["generated_at"])
    html = namespace["render_report"](hostile, config, reference)
    vectors.append(dict(label=label, name=hostile, config=config, report=data,
                        sha256=hashlib.sha256(html.encode()).hexdigest()))

for mask in range(16):
    config = dict(template="health", patch_days=30, sections=[s for i, s in enumerate(sections) if mask & (1 << i)])
    add(f"health-sections-{mask}", config, report)
for template in ["patches", "issues", "inventory"]:
    add(template, dict(template=template, patch_days=7, sections=sections), report)
empty = copy.deepcopy(report)
empty.update(agents=[], alerts=[], alerts_truncated=False, site_scope=[], generated_at="2026-09-24T12:00:00+02:00")
empty["summary"] = dict.fromkeys(report["summary"], 0)
add("empty", dict(template="health", patch_days=1, sections=sections), empty)
topic = dict(notes=[hostile], metrics=[dict(label=hostile, value=0), dict(label="Fraction", value=12.5)],
             actions=[dict(title=hostile, text=hostile)], table_title=hostile,
             headers=[hostile, "Wert"], rows=[[hostile, True], [None, False], [12.5, 0]], empty_message=hostile)
for template in ["software", "low_ram", "low_disk", "reboots", "offline", "printers", "inventory"]:
    data = {**report, "topic": topic}
    add(template+"-topic", dict(template=template, patch_days=30, sections=sections), data)
    add(template+"-empty", dict(template=template, patch_days=30, sections=sections), {**data, "topic": {**topic, "rows": [], "metrics": [], "actions": []}})
rows = [["same", "A", "Hardware", "CPU", hostile], ["same", "A", "Software", "OS", "Linux"],
        ["same", "A", "Hardware", "RAM", "16 GB"], ["same", "B", "Hardware", "CPU", "ARM"]]
groups = [dict(name="same", site="A", row_start=0, row_count=3), dict(name="same", site="B", row_start=3, row_count=1)]
add("inventory-groups", dict(template="inventory", patch_days=30, sections=sections),
    {**report, "topic": {**topic, "rows": rows, "device_groups": groups}})
add("printer-fractional-summary", dict(template="printers", patch_days=30, sections=sections),
    {**report, "summary": {"total_printers": 1, "printed_pages_measured": 12.5, "open_alerts": 0}, "topic": topic})

path = root / "internal/jobs/testdata/report_render.json"
output = json.dumps(vectors, ensure_ascii=False, indent=2) + "\n"
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--check", action="store_true")
args = parser.parse_args()
if args.check:
    assert path.read_text() == output, "Regenerate renderer reference vectors"
else:
    path.write_text(output)
print(f"{len(vectors)} Python report rendering vectors verified")
