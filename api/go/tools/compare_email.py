"""Email-test endpoint against Django, using only a loopback SMTP receiver."""

import hashlib
import json
import queue
import socketserver
import threading
from email import policy
from email.parser import BytesParser


def run(seed, go_request, snapshot):
    from accounts.models import Role
    from core.models import CoreSettings
    from django.core.cache import cache
    from rest_framework.test import APIClient

    messages = queue.Queue()

    class SMTP(socketserver.StreamRequestHandler):
        def handle(self):
            self.connection.settimeout(5)
            self.wfile.write(b"220 local test\r\n")
            envelope = []
            while line := self.rfile.readline():
                command = line.decode().strip()
                verb = command.upper()
                if verb.startswith(("EHLO", "HELO")):
                    self.wfile.write(b"250-local test\r\n250 SIZE 1000000\r\n")
                elif verb.startswith(("MAIL FROM:", "RCPT TO:")):
                    envelope.append(command.split(":", 1)[1].split(">", 1)[0].strip("<"))
                    self.wfile.write(b"250 ok\r\n")
                elif verb == "DATA":
                    self.wfile.write(b"354 data\r\n")
                    data = bytearray()
                    while (line := self.rfile.readline()) not in (b".\r\n", b""):
                        data.extend(line[1:] if line.startswith(b"..") else line)
                    parsed = BytesParser(policy=policy.default).parsebytes(data)
                    messages.put((envelope, str(parsed["Subject"]), str(parsed["From"]), str(parsed["To"]),
                                  parsed.get_content().replace("\r\n", "\n")))
                    self.wfile.write(b"250 accepted\r\n")
                elif verb == "QUIT":
                    self.wfile.write(b"221 bye\r\n")
                    return
                else:
                    self.wfile.write(b"500 unsupported\r\n")

    with socketserver.ThreadingTCPServer(("127.0.0.1", 0), SMTP) as server:
        server.daemon_threads = True
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()

        def setup(mode):
            seed()
            Role.objects.filter(pk=1).update(can_edit_core_settings=mode != "denied")
            CoreSettings.objects.update(
                smtp_host="127.0.0.1", smtp_port=server.server_address[1], smtp_requires_auth=False,
                smtp_from_email="sender@example.com", smtp_from_name="Büro",
                email_alert_recipients=["one@example.com", "two@example.com"],
            )
            if mode == "unconfigured":
                CoreSettings.objects.update(smtp_host="")
            elif mode == "no-recipients":
                CoreSettings.objects.update(email_alert_recipients=[])
            elif mode == "auth-missing":
                CoreSettings.objects.update(smtp_requires_auth=True, smtp_host_password="")
            cache.clear()

        count = 0
        try:
            for mode, user_id in [("relay", 1), ("relay", 2), ("relay", 3), ("relay", 5), ("relay", 6),
                                  ("denied", 2), ("unconfigured", 1), ("no-recipients", 1), ("auth-missing", 1)]:
                setup(mode)
                client = APIClient(raise_request_exception=False)
                token = hashlib.sha256(f"contract-user-{user_id}".encode()).hexdigest()
                client.credentials(HTTP_AUTHORIZATION="Token " + token)
                response = client.post("/core/emailtest/", {}, format="json")
                expected = response.status_code, json.loads(response.content)
                expected_state = snapshot()
                expected_message = messages.get(timeout=2) if response.status_code == 200 else None
                setup(mode)
                actual = go_request("POST", "/core/emailtest/", {}, user_id=user_id)
                assert actual == expected, (mode, user_id, expected, actual)
                actual_message = messages.get(timeout=2) if actual[0] == 200 else None
                assert actual_message == expected_message, (expected_message, actual_message)
                assert snapshot() == expected_state, "unexpected state change"
                assert messages.empty(), "duplicate delivery"
                count += 1
            assert go_request("POST", "/core/emailtest/", {}, headers={})[0] == 401
            assert messages.empty(), "unauthenticated delivery"
            print(f"SMTP contracts: {count} Django response, envelope and message comparisons passed")
        finally:
            server.shutdown()
            worker.join()
            seed()
