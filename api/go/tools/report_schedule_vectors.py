"""Generate independent Go scheduler vectors from the actual Python function."""
import argparse
import ast
import json
from datetime import datetime, time, timedelta, timezone
from pathlib import Path
from zoneinfo import ZoneInfo

root = Path(__file__).resolve().parents[1]
source = root.parent / "tacticalrmm/qdt_reports/delivery.py"
tree = ast.parse(source.read_text())
function = next(node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name == "next_occurrence")
namespace = dict(datetime=datetime, timedelta=timedelta, timezone=timezone, ZoneInfo=ZoneInfo)
exec(compile(ast.Module(body=[function], type_ignores=[]), str(source), "exec"), namespace)

cases = [
    ("Europe/Berlin", "2026-03-28T23:00:00+00:00", "daily", "02:30", 0, 1),
    ("Europe/Berlin", "2026-10-24T23:00:00+00:00", "daily", "02:30", 0, 1),
    ("Europe/Berlin", "2026-10-25T00:30:00+00:00", "daily", "02:30", 0, 1),
    ("Europe/Berlin", "2026-10-25T01:00:00+00:00", "daily", "02:30", 0, 1),
    ("America/New_York", "2026-03-08T05:00:00+00:00", "daily", "02:30", 0, 1),
    ("America/New_York", "2026-11-01T04:00:00+00:00", "daily", "01:30", 0, 1),
    ("Australia/Lord_Howe", "2026-10-03T12:00:00+00:00", "daily", "02:15", 0, 1),
    ("Australia/Lord_Howe", "2026-04-04T12:00:00+00:00", "daily", "01:45", 0, 1),
    ("Pacific/Apia", "2011-12-29T22:00:00+00:00", "daily", "09:00", 0, 1),
    ("UTC", "2026-01-31T12:00:00+00:00", "monthly", "12:00", 0, 31),
    ("UTC", "2028-02-01T00:00:00+00:00", "monthly", "12:00", 0, 29),
    ("UTC", "2026-09-24T00:00:00+00:00", "weekly", "08:30", 0, 1),
    ("Asia/Kathmandu", "2026-09-24T00:00:00+00:00", "daily", "08:30", 0, 1),
    ("Europe/Berlin", "2026-03-28T23:00:00+00:00", "weekly", "02:30", 6, 1),
    ("Europe/Berlin", "2026-03-28T23:00:00+00:00", "monthly", "02:30", 0, 29),
]
vectors = []
for zone, after, frequency, clock, weekday, month_day in cases:
    values = dict(timezone=zone, frequency=frequency, run_time=time.fromisoformat(clock), weekday=weekday, month_day=month_day)
    expected = namespace["next_occurrence"](values, datetime.fromisoformat(after))
    vectors.append(dict(timezone=zone, after=after, frequency=frequency, run_time=clock, weekday=weekday,
                        month_day=month_day, expected=expected.isoformat()))
output = json.dumps(vectors, indent=2) + "\n"
path = root / "internal/jobs/testdata/report_schedule.json"
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--check", action="store_true")
args = parser.parse_args()
if args.check:
    assert path.read_text() == output, "Regenerate scheduler reference vectors"
else:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(output)
print(f"{len(vectors)} Python report schedule vectors verified")
