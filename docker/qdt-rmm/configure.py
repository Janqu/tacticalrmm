"""Create fresh local qdt-rmm credentials without overwriting existing ones."""
import os
from pathlib import Path
import secrets

root = Path(__file__).resolve().parents[2]
path = root / ".env"
values = {
    "COMPOSE_PROJECT_NAME": "qdt-rmm",
    "HTTP_PORT": "8088",
    "BIND_ADDRESS": "127.0.0.1",
    "PUBLIC_ORIGINS": "http://localhost:8088,http://127.0.0.1:8088",
    "ROOT_USER": "admin",
    "POSTGRES_PASSWORD": secrets.token_hex(32),
    "POSTGRES_ADMIN_PASSWORD": secrets.token_hex(32),
    "API_SECRET_KEY": secrets.token_hex(48),
    "NATS_PASSWORD": secrets.token_hex(32),
    "BOOTSTRAP_ADMIN_PASSWORD": secrets.token_urlsafe(24),
}
try:
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
except FileExistsError:
    raise SystemExit(".env already exists; credentials were not changed.")
with os.fdopen(fd, "w") as output:
    output.write("\n".join(f"{key}={value}" for key, value in values.items()) + "\n")
print(f"Created {path} (0600). Login: admin, password: BOOTSTRAP_ADMIN_PASSWORD in that file.")
