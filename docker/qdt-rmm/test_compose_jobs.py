"""Render Compose with synthetic configuration; never start services or read .env.

Run: python3 docker/qdt-rmm/test_compose_jobs.py
Requires the Docker CLI with Compose, but no running Docker daemon.
"""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]


class ComposeJobsTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        docker = shutil.which("docker")
        if docker is None:
            raise RuntimeError("Docker CLI with Compose is required for this configuration test")
        cls.temporary = tempfile.TemporaryDirectory(prefix="qdt-compose-contract-")
        cls.addClassCleanup(cls.temporary.cleanup)
        temporary = Path(cls.temporary.name)
        dotenv = temporary / "synthetic.env"
        dotenv.write_text("\n".join(f"{key}=local-contract-only" for key in (
            "POSTGRES_ADMIN_PASSWORD", "POSTGRES_PASSWORD", "NATS_PASSWORD",
            "API_SECRET_KEY", "BOOTSTRAP_ADMIN_PASSWORD")) + "\n")
        # Shell exports (including COMPOSE_PROFILES) must not weaken the test or
        # interpolate real secrets. Explicit --env-file disables auto .env use.
        # HOME is needed for Docker's CLI plugin discovery, not Compose input.
        cls.environment = {"PATH": os.environ.get("PATH", ""), "HOME": str(Path.home()),
                           "COMPOSE_DISABLE_ENV_FILE": "1"}
        cls.command = [docker, "compose", "--env-file", str(dotenv),
                       "--project-directory", str(ROOT), "-f", str(ROOT / "compose.yaml")]
        cls.default_services = cls.render("config", "--services").splitlines()
        cls.config = json.loads(cls.render("--profile", "jobs", "config", "--format", "json"))

    @classmethod
    def render(cls, *arguments):
        result = subprocess.run(cls.command + list(arguments), cwd=ROOT,
                                env=cls.environment, capture_output=True, text=True, timeout=30)
        if result.returncode:
            # Only synthetic inputs are used, nevertheless omit rendered config
            # from failures so this test can never become a secret dump.
            raise RuntimeError(f"Compose configuration rendering failed ({result.returncode}): {result.stderr.strip()}")
        return result.stdout

    def test_jobs_require_profile_and_default_to_one_shot_dry_run(self):
        self.assertNotIn("jobs", self.default_services)
        self.assertIn("api", self.default_services)
        jobs = self.config["services"]["jobs"]
        self.assertEqual(jobs["profiles"], ["jobs"])
        self.assertEqual(jobs["entrypoint"], ["/app/qdt-rmm-jobs"])
        self.assertEqual(jobs["command"], ["--job", "prune-snmp-readings", "--dry-run"])
        self.assertEqual(jobs["restart"], "no")
        self.assertEqual(jobs["depends_on"]["api"]["condition"], "service_healthy")
        self.assertNotIn("ports", jobs)
        for name, service in self.config["services"].items():
            if name != "jobs":
                self.assertNotIn("jobs", service.get("depends_on", {}), name)

    def test_jobs_share_api_connections_without_enabling_delivery(self):
        services = self.config["services"]
        api, jobs = services["api"], services["jobs"]
        self.assertEqual(jobs["image"], api["image"])
        self.assertEqual(jobs["build"]["context"], api["build"]["context"])
        for key in ("DATABASE_URL", "NATS_URL", "NATS_USER", "NATS_PASSWORD"):
            self.assertEqual(jobs["environment"][key], api["environment"][key], key)
        for service in (api, jobs):
            for key in ("QDT_EMAIL_DELIVERIES_ENABLED", "QDT_MATRIX_DELIVERIES_ENABLED"):
                self.assertEqual(service["environment"][key], "false", key)

    def test_fresh_database_mounts_every_migration_before_grants(self):
        init_directory = "/docker-entrypoint-initdb.d/"
        mounts = [volume for volume in self.config["services"]["db"]["volumes"]
                  if volume["target"].startswith(init_directory)]
        migrations = sorted((ROOT / "api/go/migrations").glob("*.sql"))
        self.assertTrue(migrations, "No migrations found")
        expected = [ROOT / "docker/qdt-rmm/000-role.sh", *migrations,
                    ROOT / "docker/qdt-rmm/999-grants.sql"]
        self.assertEqual([Path(volume["source"]) for volume in mounts], expected)
        targets = [volume["target"] for volume in mounts]
        self.assertEqual(targets, sorted(targets), "Postgres executes init files alphabetically")
        self.assertEqual(len(targets), len(set(targets)), "Duplicate init target masks a migration")
        for volume, source in zip(mounts, expected):
            self.assertEqual(volume["type"], "bind")
            self.assertTrue(volume.get("read_only"), source.name)
            self.assertTrue(source.is_file(), source.name)
            self.assertEqual(volume["target"], init_directory + source.name)

    def test_api_image_builds_and_copies_jobs_binary(self):
        dockerfile = (ROOT / "api/go/Dockerfile").read_text().replace("\\\n", " ")
        self.assertRegex(dockerfile, re.compile(
            r"go build[^\n]*-o\s+/out/qdt-rmm-jobs\s+\./cmd/scheduled-jobs(?:\s|$)"))
        runtime = dockerfile.split("FROM ")[-1]
        self.assertRegex(runtime, r"COPY\s+--from=build\s+/out/\s+/app/")
        self.assertRegex(runtime, r'CMD\s+\["/app/qdt-rmm-api"\]')
        self.assertRegex(runtime, r"USER\s+qdt-rmm")


if __name__ == "__main__":
    unittest.main()
