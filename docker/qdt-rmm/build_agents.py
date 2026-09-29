"""Build QDT agents; optionally sign Windows artifacts before publishing them."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
from urllib.parse import urlsplit

TARGETS = [("linux", "amd64"), ("linux", "arm64"), ("windows", "amd64"),
           ("windows", "386"), ("darwin", "amd64"), ("darwin", "arm64")]


def signing_config(env):
    pfx, password = env.get("QDT_CODESIGN_PFX"), env.get("QDT_CODESIGN_PASSWORD_FILE")
    if not pfx and not password:
        return None
    if not pfx or not password:
        raise ValueError("Set both QDT_CODESIGN_PFX and QDT_CODESIGN_PASSWORD_FILE.")
    tool = shutil.which("osslsigncode")
    if not tool:
        raise ValueError("Windows signing requires osslsigncode on PATH.")
    paths = {"pfx": Path(pfx).expanduser().resolve(),
             "password": Path(password).expanduser().resolve()}
    if env.get("QDT_CODESIGN_CA_FILE"):
        paths["ca"] = Path(env["QDT_CODESIGN_CA_FILE"]).expanduser().resolve()
    for label, path in paths.items():
        if not path.is_file():
            raise ValueError(f"Signing {label} file is missing.")
        if label in {"pfx", "password"} and path.stat().st_mode & 0o077:
            raise ValueError(f"Signing {label} file must only be accessible to its owner (chmod 600).")
    timestamp = env.get("QDT_CODESIGN_TIMESTAMP_URL", "http://timestamp.digicert.com")
    url = urlsplit(timestamp)
    if url.scheme not in {"http", "https"} or not url.hostname or url.username or url.password:
        raise ValueError("Set a valid HTTP(S) RFC3161 timestamp URL.")
    return {**paths, "tool": tool, "timestamp": timestamp}


def build_agent(source, output, platform, arch, signing=None):
    name = f"qdt-rmm-agent-{platform}-{arch}" + (".exe" if platform == "windows" else "")
    # Build and verify on the same filesystem before replacing a published artifact.
    with tempfile.TemporaryDirectory(prefix=".build-", dir=output.parent) as tmp:
        artifact = Path(tmp) / name
        subprocess.run(
            ["go", "build", "-trimpath", "-ldflags=-s -w", "-o", str(artifact), "."],
            cwd=source, env={**os.environ, "GOOS": platform, "GOARCH": arch, "CGO_ENABLED": "0"},
            check=True,
        )
        signed = signing is not None and platform == "windows"
        if signed:
            verified = Path(tmp) / ("signed-" + name)
            subprocess.run([
                signing["tool"], "sign", "-pkcs12", str(signing["pfx"]),
                "-readpass", str(signing["password"]), "-h", "sha256",
                "-n", "QDT RMM Agent", "-ts", signing["timestamp"],
                "-in", str(artifact), "-out", str(verified),
            ], check=True)
            command = [signing["tool"], "verify", "-in", str(verified)]
            if "ca" in signing:
                command += ["-CAfile", str(signing["ca"])]
            subprocess.run(command, check=True)
            artifact = verified
        artifact.replace(output / name)
    print(f"Built {name} ({'signed and verified' if signed else 'unsigned local build'})", flush=True)


def main():
    root = Path(__file__).resolve().parents[2]
    source = root.parent / "rmmagent"
    output = Path(__file__).resolve().parent / "artifacts"
    signing = signing_config(os.environ)
    output.mkdir(exist_ok=True)
    for platform, arch in TARGETS:
        build_agent(source, output, platform, arch, signing)


if __name__ == "__main__":
    main()
