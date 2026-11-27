#!/usr/bin/env python3
"""Install the isolated Remote Background page, retaining the active frontend."""
import hashlib
import json
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
import sys
import tarfile
import time


def digest(data):
    return hashlib.sha256(data).hexdigest()


def public(path):
    return subprocess.check_output(["curl", "-fsS", "--max-time", "30", "https://rmm.q-dt.de/" + path])


def wait_public(path, expected_sha):
    # Nginx reload returns before its replacement workers accept requests.
    for attempt in range(20):
        if digest(public(path)) == expected_sha:
            return
        if attempt < 19:
            time.sleep(0.25)
    raise AssertionError("Public page differs after worker transition: " + path)


def deploy(archive, expected_sha):
    assert digest(archive.read_bytes()) == expected_sha, "Archive hash differs"
    conf = Path("/etc/nginx/sites-enabled/frontend.conf")
    before = conf.read_text()
    roots = set(re.findall(r"root (/var/www/rmm/releases/[^;]+);", before))
    assert len(roots) == 1, "Expected one active frontend release"
    old = Path(roots.pop())
    assert old.is_dir() and not (old / "remote-background").exists(), "Unexpected deployment base"
    assert "location ^~ /remotebackground/" not in before, "Remote Background already isolated"
    tag = "qdt-web-remote-background-20261028-" + str(time.time_ns() // 1000000)
    release = old.parent / tag
    backup = Path("/var/backups") / tag
    shutil.copytree(old, release, symlinks=True)
    dest = release / "remote-background"
    dest.mkdir()
    hashes = {}
    with tarfile.open(archive, "r:gz") as package:
        for member in package.getmembers():
            relative = PurePosixPath(member.name)
            assert not relative.is_absolute() and ".." not in relative.parts, "Unsafe archive path"
            assert member.isfile() or member.isdir(), "Only regular files and directories allowed"
            target = dest / str(relative)
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
                continue
            data = package.extractfile(member).read()
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(data)
            target.chmod(0o644)
            hashes[str(relative)] = digest(data)
    assert "index.html" in hashes and any(name.endswith(".js") for name in hashes), "Incomplete release"
    # Every pre-existing frontend file must remain byte-for-byte identical.
    for file in old.rglob("*"):
        if file.is_file():
            assert digest(file.read_bytes()) == digest((release / file.relative_to(old)).read_bytes()), str(file)
    main_location = before[before.index("    location / {\n"):before.index("    location /rmm-custom/ {\n")]
    assert main_location.count("location / {") == 1 and main_location.count("try_files $uri $uri/ /index.html;") == 1
    isolated = main_location.replace("location / {", "location ^~ /remotebackground/ {", 1).replace(
        "try_files $uri $uri/ /index.html;", "try_files /remote-background/index.html =404;", 1)
    after = before.replace("    location / {\n", isolated + "    location / {\n", 1).replace(str(old), str(release))
    backup.mkdir(mode=0o700)
    (backup / "frontend.conf").write_text(before)
    rollback = backup / "rollback.sh"
    rollback.write_text(f"#!/bin/sh\nset -eu\ncp {backup}/frontend.conf {conf}\nnginx -t\nsystemctl reload nginx\n")
    rollback.chmod(0o700)
    (backup / "manifest.json").write_text(json.dumps({"previous": str(old), "release": str(release), "archiveSHA256": expected_sha, "files": hashes}, indent=2))
    assert conf.read_text() == before, "Frontend config changed during preparation"
    switched = False
    try:
        temporary = conf.with_suffix(".remote-background.tmp")
        temporary.write_text(after)
        temporary.chmod(0o644)
        temporary.replace(conf)
        switched = True
        subprocess.run(["nginx", "-t"], check=True)
        subprocess.run(["systemctl", "reload", "nginx"], check=True)
        wait_public("remotebackground/__deployment_probe__", hashes["index.html"])
        for name, sha in hashes.items():
            assert digest(public("remote-background/" + name)) == sha, "Public artifact differs: " + name
        for url, file in [("", "index.html"), ("env-config.js", "env-config.js"), ("tickets", "service-desk/index.html"), ("documentation", "service-desk/index.html")]:
            assert digest(public(url)) == digest((old / file).read_bytes()), "Existing page changed: " + url
        subprocess.run(["systemctl", "is-active", "nginx", "rmm-go-trial", "rmm-go-installer"], check=True)
        (backup / "VERIFIED").write_text("Public entry and every isolated asset match; existing pages unchanged.\n")
        print(json.dumps({"release": str(release), "backup": str(backup), "archiveSHA256": expected_sha, "filesVerified": len(hashes), "status": "deployed"}))
    except BaseException:
        if switched:
            conf.write_text(before)
            subprocess.run(["nginx", "-t"], check=True)
            subprocess.run(["systemctl", "reload", "nginx"], check=True)
        raise


if __name__ == "__main__":
    assert len(sys.argv) == 3, "Usage: deploy.py ARCHIVE SHA256"
    deploy(Path(sys.argv[1]), sys.argv[2])
