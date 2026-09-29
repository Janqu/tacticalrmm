"""Built-in metric_map/thresholds presets for management cards whose overall
health OID is a single well-documented scalar - verified against public MIB
references (HPE CPQHLTH-MIB, Dell's OMSA/iDRAC ObjectStatusEnum).

Deliberately does NOT cover firewalls or QNAP/NAS: those vary too much per
model/vendor to hardcode safely. Discover a real device once and save it as a
SnmpDevicePreset (see models.py) instead.

Single source of truth for the web UI (SnmpDeviceForm/SnmpScanDialog) and the
MCP chat tools alike - both read these through GetAddSnmpDevicePresets, so a
model change here does not need to be kept in sync anywhere else.

thresholds are intentionally left empty: a device with no thresholds of its
own already inherits DEFAULT_THRESHOLDS[device_type] from alerting.py, which
covers both the "health." (iLO) and "idrac." prefixes - restating them here
would just be a second copy of the same numbers to keep in sync.
"""

BUILTIN_SNMP_PRESETS = [
    {"id": "builtin-usw", "name": "Ubiquiti UniFi USW – automatische Ports",
     "device_type": "switch", "vendor": "ubiquiti", "metric_map": {}, "thresholds": {}},
    {
        "id": "builtin-ilo",
        "name": "HPE iLO/ProLiant-Grundwerte",
        "device_type": "server",
        "vendor": "ilo",
        "built_in": True,
        "metric_map": {
            "health.overall": {"oid": "1.3.6.1.4.1.232.6.1.3"},
            "health.thermal": {"oid": "1.3.6.1.4.1.232.6.2.6.1"},
            "health.fan": {"oid": "1.3.6.1.4.1.232.6.2.6.4"},
            "health.power_supply": {"oid": "1.3.6.1.4.1.232.6.2.9.1"},
        },
        "thresholds": {},
    },
    {
        "id": "builtin-idrac",
        "name": "Dell iDRAC-Grundwerte",
        "device_type": "server",
        "vendor": "idrac",
        "built_in": True,
        "metric_map": {
            "idrac.overall": {"oid": "1.3.6.1.4.1.674.10892.5.2.1.0"},
            "idrac.storage": {"oid": "1.3.6.1.4.1.674.10892.5.2.3.0"},
        },
        "thresholds": {},
    },
]


def builtin_presets_for(device_type: str | None) -> list[dict]:
    if not device_type:
        return list(BUILTIN_SNMP_PRESETS)
    return [p for p in BUILTIN_SNMP_PRESETS if p["device_type"] == device_type]


def builtin_preset_for_vendor(vendor: str, device_type: str) -> "dict | None":
    return next(
        (p for p in BUILTIN_SNMP_PRESETS if p["vendor"] == vendor and p["device_type"] == device_type),
        None,
    )
