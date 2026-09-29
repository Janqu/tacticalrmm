"""Real Django comparisons for the fixed 90-day SNMP reading retention job."""
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from unittest.mock import patch
from urllib.parse import urlparse


def run(seed, binary, dsn):
    from django.db import connection, transaction
    from qdt_snmp.models import SnmpDevice, SnmpReading
    from qdt_snmp.tasks import prune_old_readings

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        assert cursor.fetchone()[0].startswith("go_contract_")
    now = datetime(2026, 9, 25, 12, 0, tzinfo=timezone.utc)
    count = 0

    def setup():
        SnmpDevice.objects.all().delete()
        seed()
        SnmpDevice.objects.bulk_create([
            SnmpDevice(id=51, site_id=1, name="enabled", ip="192.0.2.1"),
            SnmpDevice(id=52, site_id=1, name="disabled", ip="192.0.2.2", enabled=False),
        ])
        for device in (51, 52):
            for index, offset in enumerate((-1, 0, 1)):
                reading_id = device * 10 + index
                SnmpReading.objects.bulk_create([SnmpReading(id=reading_id, device_id=device,
                    metric="supply.black", value=45 if index else None, text="fixture")])
                SnmpReading.objects.filter(pk=reading_id).update(
                    timestamp=now-timedelta(days=90)+timedelta(microseconds=offset))

    def state():
        return (list(SnmpDevice.objects.order_by("id").values()),
                list(SnmpReading.objects.order_by("id").values()))

    def command(*args, at=now):
        result = subprocess.run([str(binary), "--job", "prune-snmp-readings",
            "--now", at.isoformat(), *args], env=os.environ | {"DATABASE_URL": dsn},
            capture_output=True, text=True, timeout=40)
        return result.returncode, json.loads(result.stdout) if result.stdout else None, result.stderr

    try:
        setup()
        before = state()
        with transaction.atomic():
            with patch("django.utils.timezone.now", return_value=now):
                assert prune_old_readings() == "pruned 2"
            expected = state()
            transaction.set_rollback(True)
        code, report, error = command("--dry-run")
        assert code == 0 and report["eligible"] == 2 and report["updated"] == 0 and state() == before, (report, error)
        count += 1
        code, report, error = command()
        assert code == 0 and report["updated"] == 2 and state() == expected, (report, error)
        count += 1
        assert command()[1]["updated"] == 0 and state() == expected
        count += 1

        setup()
        with ThreadPoolExecutor(max_workers=2) as executor:
            results = list(executor.map(lambda _: command(), range(2)))
        assert all(result[0] == 0 for result in results), results
        assert sum(result[1]["updated"] for result in results) == 2, results
        assert SnmpReading.objects.count() == 4 and SnmpDevice.objects.count() == 2
        count += 1

        # The same instant in another timezone must preserve the strict cutoff.
        setup()
        code, report, error = command(at=now.astimezone(timezone(timedelta(hours=5, minutes=30))))
        assert code == 0 and report["updated"] == 2 and SnmpReading.objects.count() == 4, (report, error)
        count += 1

        # This task retains Python's fixed policy even when other jobs' flag is present.
        setup()
        code, report, error = command("--older-than-days", "0")
        assert code == 0 and report["updated"] == 2 and SnmpReading.objects.count() == 4, (report, error)
        count += 1

        setup()
        before = state()
        code, _, _ = command(at=datetime(1, 1, 2, tzinfo=timezone.utc))
        assert code != 0 and state() == before
        count += 1

        # A failed deletion must not partially remove readings or their devices.
        with connection.cursor() as cursor:
            cursor.execute("CREATE TABLE retain_reading (reading_id bigint REFERENCES qdt_snmp_snmpreading(id))")
            cursor.execute("INSERT INTO retain_reading VALUES(520)")
        try:
            assert command()[0] != 0 and state() == before
        finally:
            with connection.cursor() as cursor:
                cursor.execute("DROP TABLE retain_reading")
        count += 1

        SnmpReading.objects.all().delete()
        before = state()
        with patch("django.utils.timezone.now", return_value=now):
            assert prune_old_readings() == "pruned 0"
        code, report, error = command()
        assert code == 0 and report["updated"] == 0 and state() == before, (report, error)
        count += 1
        print(f"SNMP retention: {count} Django/state/concurrency contracts passed")
    finally:
        SnmpDevice.objects.all().delete()
        seed()
