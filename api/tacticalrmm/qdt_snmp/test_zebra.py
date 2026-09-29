import importlib.util
from pathlib import Path
from unittest.mock import patch
spec = importlib.util.spec_from_file_location("probe", Path(__file__).parent / "probe" / "snmp_probe.py")
p = importlib.util.module_from_spec(spec)
spec.loader.exec_module(p)
assert p.is_zebra("Zebra Technologies ZD621-203dpi ZPL")
assert not p.is_zebra("Brother NC-9600h")
def status(state=3, raw="0000", index="7"):
    return p.zebra_status({p.HR_PRINTER_STATUS+index: state, p.HR_PRINTER_ERRORS+index: raw})
assert status()["printer.state"] == 1
assert status(4)["printer.state"] == 2
assert status(5)["printer.state"] == 3
assert status(raw="4000")["printer.error.media_out"] == 1
assert status(raw="4000")["printer.state"] == 5
assert status(raw="0800")["printer.error.cover_open"] == 1
assert status(raw="8000")["printer.state"] == 4
assert status(raw="0020")["printer.error.supply_missing"] == 1
assert status(raw="0001")["printer.state"] == 0
assert status(raw="bad")["printer.state"] == 0
assert p.zebra_status({})["printer.state"] == 0
with patch.object(p, "snmp_walk", side_effect=TimeoutError):
    assert p.poll_zebra_status("x", 161, "public", 1, 0)["printer.state"] == 0
# Binary status must survive BER, including high bits and trailing zero bytes.
vb = p._tlv(p.SEQUENCE, p._enc_oid(p.HR_PRINTER_ERRORS+"7") + p._tlv(p.OCTET_STRING, bytes.fromhex("8000")))
pdu = p._tlv(p.GET_RESPONSE, p._enc_int(12)+p._enc_int(0)+p._enc_int(0)+p._tlv(p.SEQUENCE,vb))
packet = p._tlv(p.SEQUENCE,p._enc_int(1)+p._tlv(p.OCTET_STRING,b"public")+pdu)
assert p.parse_response(packet, 12)[p.HR_PRINTER_ERRORS+"7"] == "8000"
print("Zebra recognition, status, binary decoding and timeout checks passed")
