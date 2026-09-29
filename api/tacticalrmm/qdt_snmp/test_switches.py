"""Offline wire/partial-response checks; run directly with Python."""
import importlib.util
from pathlib import Path
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("probe", Path(__file__).parent / "probe/snmp_probe.py")
p = importlib.util.module_from_spec(spec)
spec.loader.exec_module(p)
root = "1.3.6.1.2.1.2.2.1.2"
responses = {
    root: {root + ".7": "Port 7", root + ".49": "Uplink", "1.3.6.1.2.1.2.2.1.3.1": 6},
    p.SWITCH_COLUMNS["in_octets"]: {p.SWITCH_COLUMNS["in_octets"] + ".49": 2**64-1},
    p.SWITCH_COLUMNS["oper_status"]: {p.SWITCH_COLUMNS["oper_status"] + ".7": 1},
    "1.3.6.1.2.1.105.1.1.1.6": {"1.3.6.1.2.1.105.1.1.1.6.1.2": 3},
}

def exchange(host, port, community, oids, timeout, retries, tag):
    assert tag == 0xA5 and retries == 0 and timeout <= 2
    return responses.get(oids[0], {})

with patch.object(p, "_exchange", side_effect=exchange):
    result = p.poll_switch("test", 161, "public", 2)
assert [x["index"] for x in result["ports"]] == [7, 49]
assert result["ports"][1]["in_octets"] == "18446744073709551615"
assert "oper_status" not in result["ports"][1]
assert result["poe_ports"] == [{"group": 1, "port": 2, "status": 3}]
assert not result["incomplete"]
# An unresponsive optional table cannot erase successful base monitoring.
with patch.object(p, "_exchange", side_effect=TimeoutError), patch.object(p, "poll_generic", return_value=("USW-48", None, {"uptime.seconds": 12})):
    result = p.poll_device({"id": 1, "device_type": "switch", "ip": "x", "port": 161, "community": "public"}, 2, 0)
assert result["reachable"] and result["metrics"]["uptime.seconds"] == 12
assert result["switch_snapshot"]["incomplete"]
# Misbehaving agents must not cause unbounded walks.
with patch.object(p, "_exchange", return_value={root: "loop"}) as call:
    assert not p.poll_switch("x", 161, "public", 2)["ports"]
    assert call.call_count <= 3
# Check GETBULK's max-repetitions field in the encoded request.
_, message, _ = p._read_tlv(p.build_get("public", [root], 123, 0xA5), 0)
_, _, offset = p._read_tlv(message, 0)
_, _, offset = p._read_tlv(message, offset)
tag, body, _ = p._read_tlv(message, offset)
assert tag == 0xA5
_, _, offset = p._read_tlv(body, 0)
_, _, offset = p._read_tlv(body, offset)
_, repetitions, _ = p._read_tlv(body, offset)
assert int.from_bytes(repetitions, "big") == 16
print("Switch sparse indices, exact counters, PoE indices, optional timeout and GETBULK checks passed")

for name in ("USW-Pro-Max-24-PoE", "USW-48", "UniFi Switch 24", "US-8-60W", "US-48-500W", "US-XG-6POE"):
    assert p.discovery_hint(name)["device_type"] == "switch", name
assert p.discovery_hint("Linux", "USW-24-PoE")["device_type"] == "switch"
assert p.discovery_hint("Brother NC-9600h, Firmware Ver.1.27")["device_type"] == "printer"
assert p.discovery_hint("Ubiquiti U6 Pro") == {}
assert p.discovery_hint("Linux", "AP-Empfang") == {}
print("Switch and Brother discovery hints passed; access points stay unclassified")

class NameOnlySocket:
    def __init__(self, *args):
        self.answered = False
    def sendto(self, *args):
        pass
    def settimeout(self, *args):
        pass
    def close(self):
        pass
    def recvfrom(self, size):
        if self.answered:
            raise p.socket.timeout()
        self.answered = True
        vb = p._tlv(p.SEQUENCE, p._enc_oid(p.SYS_NAME) + p._tlv(p.OCTET_STRING, b"USW-Pro-24-PoE"))
        pdu = p._tlv(p.GET_RESPONSE, p._enc_int(1) + p._enc_int(0) + p._enc_int(0) + p._tlv(p.SEQUENCE, vb))
        return p._tlv(p.SEQUENCE, p._enc_int(1) + p._tlv(p.OCTET_STRING, b"public") + pdu), ("192.0.2.1", 161)
with patch.object(p.socket, "socket", NameOnlySocket):
    found = p.scan_subnet("192.0.2.1/32", 161, "public", .01, 0)
assert len(found) == 1 and found[0]["device_type"] == "switch" and found[0]["sys_descr"] == ""
print("Discovery retains SNMP responders without sysDescr")
