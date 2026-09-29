"""Matrix text notifications. Never downgrade an encrypted room to plaintext."""
import re
from urllib.parse import quote, urlsplit

import requests


class MatrixError(Exception):
    pass


def validate_destination(homeserver, room_id):
    url = urlsplit(homeserver)
    if (url.scheme != "https" or not url.hostname or url.username or url.password
            or url.query or url.fragment or url.path not in ("", "/")):
        raise ValueError("Homeserver muss eine HTTPS-Adresse ohne Pfad oder Zugangsdaten sein.")
    if not re.fullmatch(r"![^\s/:]+:[^\s/]+", room_id):
        raise ValueError("Eine Matrix-Raum-ID (!…:server) ist erforderlich.")
    return homeserver.rstrip("/"), quote(room_id, safe="")


def send_message(homeserver, room_id, token, body, transaction_id):
    server, room = validate_destination(homeserver, room_id)
    if not token or any(c.isspace() for c in token):
        raise MatrixError("Bot-Token fehlt oder ist ungültig.")
    headers = {"Authorization": f"Bearer {token}"}
    base = f"{server}/_matrix/client/v3/rooms/{room}"
    try:
        state = requests.get(f"{base}/state/m.room.encryption", headers=headers,
                             timeout=15, allow_redirects=False)
        if state.status_code == 200:
            raise MatrixError("Verschlüsselter Raum: Versand benötigt einen E2EE-fähigen Bot.")
        if state.status_code != 404 or state.json().get("errcode") != "M_NOT_FOUND":
            raise MatrixError(f"Raumprüfung fehlgeschlagen (HTTP {state.status_code}). Bot-Mitgliedschaft prüfen.")
        response = requests.put(f"{base}/send/m.room.message/{quote(str(transaction_id), safe='')}",
                                headers=headers, json={"msgtype": "m.notice", "body": body},
                                timeout=15, allow_redirects=False)
        if response.status_code != 200 or not response.json().get("event_id"):
            raise MatrixError(f"Matrix-Versand fehlgeschlagen (HTTP {response.status_code}).")
    except (requests.RequestException, ValueError) as exc:
        raise MatrixError("Matrix nicht erreichbar oder ungültige Serverantwort.") from None
