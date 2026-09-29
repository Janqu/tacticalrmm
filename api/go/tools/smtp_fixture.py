"""Loopback-only SMTP capture for native delivery contracts."""
import contextlib
import queue
import socketserver
import threading
from email import policy
from email.parser import BytesParser


@contextlib.contextmanager
def smtp_inbox(accept=True):
    messages = queue.Queue()

    class Receiver(socketserver.StreamRequestHandler):
        def handle(self):
            self.connection.settimeout(5)
            self.wfile.write(b"220 local test\r\n")
            while line := self.rfile.readline():
                verb = line.upper()
                if verb.startswith((b"EHLO", b"HELO")):
                    self.wfile.write(b"250 local\r\n")
                elif verb.startswith((b"MAIL", b"RCPT")):
                    self.wfile.write(b"250 ok\r\n")
                elif verb.startswith(b"DATA"):
                    self.wfile.write(b"354 data\r\n")
                    body = bytearray()
                    while (line := self.rfile.readline()) not in (b".\r\n", b""):
                        body.extend(line[1:] if line.startswith(b"..") else line)
                    messages.put(BytesParser(policy=policy.default).parsebytes(body))
                    self.wfile.write(b"250 accepted\r\n" if accept else b"451 rejected after DATA\r\n")
                elif verb.startswith(b"QUIT"):
                    self.wfile.write(b"221 bye\r\n")
                    return
                else:
                    self.wfile.write(b"500 unsupported\r\n")

    with socketserver.ThreadingTCPServer(("127.0.0.1", 0), Receiver) as server:
        server.daemon_threads = True
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield server.server_address[1], messages
        finally:
            server.shutdown()
            thread.join()
