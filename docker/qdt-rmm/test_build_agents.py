"""No compiler, certificates, network, or services needed for these checks."""
import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("build_agents", Path(__file__).with_name("build_agents.py"))
build = importlib.util.module_from_spec(spec)
spec.loader.exec_module(build)


class SigningTests(unittest.TestCase):
    def test_fail_closed_and_password_file(self):
        for failure in ("sign", "verify", None):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as tmp:
                output = Path(tmp)
                published = output / "qdt-rmm-agent-windows-amd64.exe"
                published.write_bytes(b"previous-good-exe")
                password = output / "password"
                password.write_text("never-in-argv")
                config = {"tool": "osslsigncode", "pfx": output / "certificate.pfx",
                          "password": password, "timestamp": "https://timestamp.example.test"}
                calls = []

                def run(command, **kwargs):
                    calls.append(command)
                    if command[0] == "go":
                        Path(command[command.index("-o") + 1]).write_bytes(b"unsigned")
                    elif command[1] == failure:
                        raise subprocess.CalledProcessError(1, command)
                    elif command[1] == "sign":
                        Path(command[command.index("-out") + 1]).write_bytes(b"signed")

                with patch.object(build.subprocess, "run", side_effect=run):
                    if failure:
                        with self.assertRaises(subprocess.CalledProcessError):
                            build.build_agent(output, output, "windows", "amd64", config)
                        self.assertEqual(published.read_bytes(), b"previous-good-exe")
                    else:
                        build.build_agent(output, output, "windows", "amd64", config)
                        self.assertEqual(published.read_bytes(), b"signed")
                        self.assertEqual([c[1] for c in calls], ["build", "sign", "verify"])
                self.assertNotIn("never-in-argv", str(calls))
                self.assertIn("-readpass", calls[1])
                self.assertNotIn("-pass", calls[1])
                self.assertEqual(list(output.glob(".build-*")), [])

    def test_configuration(self):
        self.assertIsNone(build.signing_config({}))
        with self.assertRaises(ValueError):
            build.signing_config({"QDT_CODESIGN_PFX": "/missing"})
        with tempfile.TemporaryDirectory() as tmp:
            pfx, password = Path(tmp) / "cert", Path(tmp) / "password"
            for path in (pfx, password):
                path.write_text("not read by configuration")
                path.chmod(0o600)
            env = {"QDT_CODESIGN_PFX": str(pfx), "QDT_CODESIGN_PASSWORD_FILE": str(password)}
            with patch.object(build.shutil, "which", return_value="/usr/bin/osslsigncode"):
                self.assertEqual(build.signing_config(env)["password"], password.resolve())
                password.chmod(0o644)
                with self.assertRaises(ValueError):
                    build.signing_config(env)


if __name__ == "__main__":
    unittest.main()
