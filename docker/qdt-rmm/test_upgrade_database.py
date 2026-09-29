"""Upgrade preview tests, plus opt-in disposable PostgreSQL database contracts.

QDT_UPGRADE_TEST_CONTAINER must name a local Docker container with PostgreSQL and
its postgres admin. Only uniquely named databases/roles created here are changed.
No existing application database or Compose volume is used.
"""
import contextlib
import importlib.util
import io
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch
import uuid


ROOT = Path(__file__).resolve().parents[2]
SCRIPT = Path(__file__).with_name("upgrade_database.py")
spec = importlib.util.spec_from_file_location("upgrade_database", SCRIPT)
upgrade = importlib.util.module_from_spec(spec)
spec.loader.exec_module(upgrade)


class UpgradePreviewTests(unittest.TestCase):
    def test_preview_never_invokes_docker_or_reads_environment_file(self):
        reads = []
        original = Path.read_text

        def read(path, *args, **kwargs):
            reads.append(path)
            self.assertNotEqual(path.name, ".env")
            return original(path, *args, **kwargs)

        output = io.StringIO()
        with patch.object(upgrade.subprocess, "run", side_effect=AssertionError("preview executed a command")), patch.object(Path, "read_text", read), contextlib.redirect_stdout(output):
            self.assertEqual(upgrade.main([]), 0)
        self.assertEqual(reads, [])
        self.assertIn("006", output.getvalue())
        self.assertIn("011", output.getvalue())

    def test_apply_sends_one_atomic_bundle_and_hides_failure_output(self):
        for returncode in (0, 1):
            output = io.StringIO()
            result = subprocess.CompletedProcess([], returncode, "private-db-output", "private-db-error")
            with patch.dict(os.environ, {"DOCKER_HOST":"unix:///tmp/local-test.sock"}, clear=True), patch.object(upgrade.subprocess, "run", return_value=result) as run, contextlib.redirect_stdout(output):
                self.assertEqual(upgrade.main(["--apply"]), returncode)
            run.assert_called_once()
            command = run.call_args.args[0]
            self.assertEqual(command[:3], ["docker", "--host", "unix:///tmp/local-test.sock"])
            self.assertEqual(command[command.index("--project-name")+1], "qdt-rmm")
            self.assertNotIn("DOCKER_CONTEXT", run.call_args.kwargs["env"])
            self.assertNotIn("DOCKER_HOST", run.call_args.kwargs["env"])
            self.assertIn("--single-transaction", command[-1])
            self.assertIn("ON_ERROR_STOP=1", command[-1])
            self.assertIn("--host=/var/run/postgresql", command[-1])
            self.assertEqual(run.call_args.kwargs["input"], upgrade.build_upgrade_sql())
            self.assertTrue(run.call_args.kwargs["capture_output"])
            self.assertNotIn("private-db-", output.getvalue())

    def test_remote_docker_host_and_context_are_rejected_before_exec(self):
        for host in ("ssh://remote.example.test", "tcp://127.0.0.1:2375", "unix:///tmp/test\ninvalid"):
            with patch.dict(os.environ, {"DOCKER_HOST":host}, clear=True), patch.object(upgrade.subprocess, "run") as run, contextlib.redirect_stdout(io.StringIO()):
                self.assertEqual(upgrade.main(["--apply"]), 1)
                run.assert_not_called()
        result = subprocess.CompletedProcess([], 0, "ssh://remote.example.test\n", "")
        with patch.dict(os.environ, {"DOCKER_CONTEXT":"remote-test", "DOCKER_HOST":"unix:///tmp/local-test.sock"}, clear=True), patch.object(upgrade.subprocess, "run", return_value=result) as run, contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(upgrade.main(["--apply"]), 1)
            run.assert_called_once()
            self.assertIn("inspect",run.call_args.args[0])
            self.assertIn("remote-test",run.call_args.args[0])

    def test_cli_preview_works_without_docker_on_path(self):
        with tempfile.TemporaryDirectory(prefix="qdt-upgrade-preview-") as directory:
            Path(directory, ".env").write_text("PREVIEW_SECRET=must-never-be-rendered\n")
            result = subprocess.run([sys.executable, str(SCRIPT)], cwd=directory,
                                    env={"PATH":"", "HOME":directory}, capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("must-never-be-rendered", result.stdout+result.stderr)


@unittest.skipUnless(os.environ.get("QDT_UPGRADE_TEST_CONTAINER"), "set QDT_UPGRADE_TEST_CONTAINER for disposable DB integration")
class UpgradeDatabaseTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.docker_host = upgrade.local_docker_host()
        cls.environment = {key:value for key,value in os.environ.items() if key not in ("DOCKER_CONTEXT","DOCKER_HOST")}

    def psql(self, sql, database="postgres", atomic=False, success=True):
        command = ["docker", "--host", self.docker_host, "exec", "-i", self.container, "psql", "-X", "--host=/var/run/postgresql", "-U", "postgres", "-d", database,
                   "--set=ON_ERROR_STOP=1", "--tuples-only", "--no-align"]
        if atomic:
            command.append("--single-transaction")
        command += ["-f", "-"]
        result = subprocess.run(command, input=sql, text=True, capture_output=True, env=self.environment, timeout=60)
        if success:
            self.assertEqual(result.returncode, 0, result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0, "injected failure unexpectedly committed")
        return result.stdout.strip()

    def setUp(self):
        self.container = os.environ["QDT_UPGRADE_TEST_CONTAINER"]
        self.database = "qdt_upgrade_test_"+uuid.uuid4().hex
        self.role = self.database+"_app"
        self.psql(f'CREATE DATABASE "{self.database}";')
        self.addCleanup(self.drop_database)
        self.psql(f'CREATE ROLE "{self.role}" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;')
        self.addCleanup(self.drop_role)
        migration_dir = ROOT / "api/go/migrations"
        self.psql((migration_dir / "000_initial.sql").read_text(), self.database)
        for name in ("001_mesh_sync.sql", "002_script_note_completion.sql", "004_matrix_delivery_queue.sql", "005_task_dispatch.sql"):
            self.psql((migration_dir / name).read_text(), self.database)
        self.psql("INSERT INTO clients_client(name,block_policy_inheritance,failing_checks) VALUES('existing customer',false,'{}'); INSERT INTO go_mesh_sync(id,generation,completed_generation) VALUES(1,7,3);", self.database)

    def drop_database(self):
        self.psql(f'DROP DATABASE IF EXISTS "{self.database}" WITH (FORCE);')

    def drop_role(self):
        # Remove database-owned grants before deleting the cluster-wide role.
        self.drop_database()
        self.psql(f'DROP ROLE IF EXISTS "{self.role}";')

    def bundle(self):
        sql = upgrade.build_upgrade_sql()
        self.assertIn("GRANT CONNECT ON DATABASE qdt_rmm TO qdt_rmm;", sql)
        return sql.replace("ON DATABASE qdt_rmm TO qdt_rmm", f'ON DATABASE "{self.database}" TO "{self.role}"').replace("TO qdt_rmm;", f'TO "{self.role}";')

    def assert_legacy_data(self):
        self.assertEqual(self.psql("SELECT name FROM clients_client;", self.database), "existing customer")
        self.assertEqual(self.psql("SELECT generation||':'||completed_generation FROM go_mesh_sync;", self.database), "7:3")

    def assert_no_upgrade_tables(self):
        self.assertEqual(self.psql("SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tablename IN ('qdt_email_delivery_queue','qdt_inventory_digest_claim','qdt_push_delivery_queue','qdt_windows_task_sync_claim','qdt_scheduled_task_claim','qdt_snmp_alert_context');", self.database), "0")
        self.assert_legacy_data()

    def test_repeat_preserves_data_and_grants_non_superuser_access(self):
        self.psql(self.bundle(), self.database, atomic=True)
        self.psql(self.bundle(), self.database, atomic=True)
        self.assert_legacy_data()
        self.assertEqual(self.psql(f"SELECT rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication FROM pg_roles WHERE rolname='{self.role}';"), "f")
        for privilege in ("SELECT", "INSERT", "UPDATE", "DELETE"):
            self.assertEqual(self.psql(f"SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tablename IN ('qdt_email_delivery_queue','qdt_inventory_digest_claim','qdt_push_delivery_queue','qdt_windows_task_sync_claim','qdt_scheduled_task_claim','qdt_snmp_alert_context') AND has_table_privilege('{self.role}',schemaname||'.'||tablename,'{privilege}');", self.database), "6")
        self.psql(f'SET ROLE "{self.role}"; INSERT INTO clients_client(name,block_policy_inheritance,failing_checks) VALUES(\'application write\',false,\'{{}}\'); UPDATE go_mesh_sync SET generation=8 WHERE id=1;', self.database)
        self.psql("CREATE TABLE upgrade_future_grant(id bigserial PRIMARY KEY);", self.database)
        self.psql(f'SET ROLE "{self.role}"; INSERT INTO upgrade_future_grant DEFAULT VALUES;', self.database)

    def test_migration_failure_rolls_back_earlier_migrations(self):
        sql = self.bundle()
        marker = "CREATE TABLE IF NOT EXISTS qdt_inventory_digest_claim"
        self.assertIn(marker, sql)
        self.psql(sql.replace(marker,"SELECT 1/0;\n"+marker,1), self.database, atomic=True, success=False)
        self.assert_no_upgrade_tables()

    def test_grant_failure_rolls_back_all_migrations(self):
        sql = self.bundle()
        marker = f'GRANT CONNECT ON DATABASE "{self.database}" TO "{self.role}";'
        self.assertIn(marker, sql)
        self.psql(sql.replace(marker,marker+"\nSELECT 1/0;",1), self.database, atomic=True, success=False)
        self.assert_no_upgrade_tables()
        self.assertEqual(self.psql(f"SELECT has_table_privilege('{self.role}','clients_client','SELECT');", self.database), "f")

    def test_missing_baseline_fails_before_upgrade(self):
        self.psql("DROP TABLE go_mesh_sync;", self.database)
        self.psql(self.bundle(), self.database, atomic=True, success=False)
        self.assertEqual(self.psql("SELECT to_regclass('qdt_email_delivery_queue') IS NULL;", self.database), "t")

    def test_incompatible_existing_table_fails_closed(self):
        self.psql("CREATE TABLE qdt_email_delivery_queue(alert_id text); INSERT INTO qdt_email_delivery_queue VALUES('preserve drifted data');", self.database)
        self.psql(self.bundle(), self.database, atomic=True, success=False)
        self.assertEqual(self.psql("SELECT alert_id FROM qdt_email_delivery_queue;", self.database), "preserve drifted data")
        self.assertEqual(self.psql("SELECT to_regclass('qdt_inventory_digest_claim') IS NULL;", self.database), "t")
        self.assert_legacy_data()


if __name__ == "__main__":
    unittest.main()
