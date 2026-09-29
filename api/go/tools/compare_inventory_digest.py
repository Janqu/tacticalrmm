"""Warranty/maintenance digest selection and local SMTP against Django."""
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from unittest.mock import patch
from urllib.parse import urlparse

from smtp_fixture import smtp_inbox


def run(seed, binary, dsn):
    from core.models import CoreSettings
    from django.core.cache import cache
    from django.db import connection
    from qdt_inventory.models import Asset
    from qdt_inventory.tasks import send_maintenance_due_digest

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        assert cursor.fetchone()[0].startswith("go_contract_")
    now = datetime(2026, 9, 25, 0, 0, tzinfo=timezone.utc)
    today = now.date()
    count = 0

    def command(dry=False):
        args = [str(binary), "--job", "inventory-due-digest", "--now", now.isoformat()]
        if dry:
            args.append("--dry-run")
        result = subprocess.run(args, env=os.environ | {"DATABASE_URL": dsn}, capture_output=True, text=True, timeout=40)
        return result.returncode, json.loads(result.stdout) if result.stdout else None, result.stderr

    def setup(port, mode="normal"):
        Asset.objects.all().delete()
        seed()
        CoreSettings.objects.update(smtp_host="" if mode=="unconfigured" else "127.0.0.1", smtp_port=port, smtp_requires_auth=False,
                                    smtp_from_email="sender@example.com", smtp_from_name="Büro",
                                    email_alert_recipients=[] if mode=="no-recipients" else ["one@example.com", "two@example.com"])
        rows = []
        for i, (state, warranty, maintenance, reminded) in enumerate([
            ("active", -1, 0, False), ("active", 30, 31, False), ("active", 31, None, False),
            ("retired", -100, 0, False), ("disposed", 0, 1, False), ("stock", None, 5, False),
            ("planned", 0, None, False), ("active", -5000, 10, True), ("active", None, None, False),
        ], 51):
            due = lambda days: today+timedelta(days=days) if days is not None else None
            rows.append(Asset(id=i, site_id=1, inventory_number=f"INV-{100-i}", name=f"Device {i} ä & <>", state=state,
                              warranty_until=due(warranty), maintenance_due=due(maintenance),
                              warranty_notified_for=due(warranty) if reminded else None))
        Asset.objects.bulk_create(rows)
        if mode == "empty":
            Asset.objects.all().update(state="disposed")
        cache.clear()

    def state():
        return list(Asset.objects.order_by("id").values("id", "warranty_until", "maintenance_due", "warranty_notified_for", "maintenance_notified_for", "version"))

    def message_value(message):
        return tuple(str(message[key]) for key in ("Subject", "From", "To")) + (message.get_content().replace("\r\n", "\n"),)

    def claims():
        with connection.cursor() as cursor:
            cursor.execute("SELECT asset_id,kind,due_date,state FROM qdt_inventory_digest_claim ORDER BY asset_id,kind")
            return cursor.fetchall()

    with smtp_inbox() as (port, inbox):
        try:
            for mode in ("normal", "empty", "unconfigured", "no-recipients"):
                setup(port, mode)
                with patch("django.utils.timezone.now", return_value=now):
                    send_maintenance_due_digest()
                expected = state()
                expected_message = message_value(inbox.get(timeout=2)) if mode=="normal" else None
                setup(port, mode)
                code, stats, error = command()
                assert code==0 and state()==expected, (mode, stats, error, expected, state())
                actual_message = message_value(inbox.get(timeout=2)) if stats["sent"] else None
                assert actual_message==expected_message, (expected_message, actual_message)
                assert inbox.empty()
                if mode in ("empty", "unconfigured", "no-recipients"):
                    assert not claims(), "no-send path consumed reminder eligibility"
                else:
                    before = state()
                    code, stats, error = command()
                    assert code==0 and stats["entries"]==0 and state()==before and inbox.empty(), (stats, error)
                count += 1

            # Dry-run consumes neither dates nor delivery claims.
            setup(port)
            before = state()
            code, stats, error = command(dry=True)
            assert code==0 and stats["entries"]==6 and not stats["sent"] and state()==before and not claims() and inbox.empty(), (stats, error)
            count += 1

            # Exactly one aggregate email for competing native invocations.
            setup(port)
            with ThreadPoolExecutor(max_workers=2) as executor:
                results = list(executor.map(lambda _: command(), range(2)))
            assert all(r[0]==0 for r in results) and sum(r[1]["sent"] for r in results)==1, results
            inbox.get(timeout=2)
            assert inbox.empty()
            count += 1

            # New dates rearm; returning to an older date after another sent date also rearms.
            for offset in (-2, -1):
                Asset.objects.filter(pk=51).update(warranty_until=today+timedelta(days=offset))
                code, stats, error = command()
                assert code==0 and stats["entries"]==1 and stats["sent"], (stats, error)
                assert Asset.objects.get(pk=51).warranty_notified_for==today+timedelta(days=offset)
                inbox.get(timeout=2)
                count += 1

            # Unconfigured email remains eligible once settings are supplied.
            setup(port, "unconfigured")
            assert command()[1]["unconfigured"]
            CoreSettings.objects.update(smtp_host="127.0.0.1")
            assert command()[1]["sent"]
            inbox.get(timeout=2)
            count += 1

            with smtp_inbox(accept=False) as (reject_port, rejected):
                setup(reject_port)
                before = state()
                code, stats, error = command()
                assert code==0 and stats["failed"] and state()==before, (stats, error)
                rejected.get(timeout=2)
                assert all(row[3]=="failed" for row in claims())
                assert command()[1]["entries"]==0 and rejected.empty(), "ambiguous SMTP result retried"
            count += 1

            # Claim failure rolls back all entries before any SMTP I/O.
            setup(port)
            before = state()
            with connection.cursor() as cursor:
                cursor.execute("ALTER TABLE qdt_inventory_digest_claim ADD CONSTRAINT reject_digest CHECK (kind <> 'maintenance') NOT VALID")
            try:
                code, _, _ = command()
                assert code!=0 and state()==before and not claims() and inbox.empty()
            finally:
                with connection.cursor() as cursor:
                    cursor.execute("ALTER TABLE qdt_inventory_digest_claim DROP CONSTRAINT reject_digest")
            count += 1
            setup(port)
            result = subprocess.run(["go", "test", "-race", "./internal/httpapi", "-run", "^TestInventoryDigestCompletion$", "-count=1"],
                                    env=os.environ | {"TRMM_INVENTORY_DIGEST_TEST_DSN": dsn}, capture_output=True, text=True, timeout=90)
            assert result.returncode == 0, (result.stdout, result.stderr)
            assert inbox.empty()
            count += 1
            print(f"Inventory digest: {count} Django/SMTP/claim contracts passed")
        finally:
            Asset.objects.all().delete()
            seed()
