# QDT SNMP

SNMPv2c polling through an online agent at the device's site. Device data,
thresholds and charts are site-scoped. Printer and UPS profiles are built in;
other device types provide generic system/interface counts or explicit OID maps.
SNMPv3, switch port throughput and comprehensive vendor profiles are not implemented.

## Deployment and existing installations

Deploy backend and frontend together. For **each existing site**, select a device
and use **Poller reparieren** after deployment. The repair refreshes the managed
script and task and installs a site-specific API identity/key. An online agent and
site-management plus script-execution permissions are required.

The legacy fleet-wide `snmp-probe` identity/key is no longer accepted by probe
endpoints. Existing pollers will stop uploading until repaired. The status banner
identifies old keys/scripts, disabled tasks and offline probe agents. The old key
and global KV entry are retained for deliberate administrative cleanup, not reused.
No repair or live device execution is performed by a source-code update itself.

Each repaired site gets `snmp-probe-{site_id}` and
`{{global.snmp_api_key_{site_id}}}`. Probe endpoint binding also enforces the site
when a service role is accidentally broadened. Scheduling is dispatched only after
the database transaction commits. Probe GET/POST endpoints accept only the reserved
site service identity with its matching, active `X-API-KEY`; dashboard sessions and
ordinary administrator API keys cannot read communities or submit measurements.

Global device presets remain readable with `can_list_sites`. Creating/deleting them
requires both `can_manage_sites` and `can_edit_core_settings`.

## Reliability fixes

- Scans preserve the selected site's community and port when opening a device.
  Changing scan inputs clears obsolete results; old requests cannot repopulate them.
- Detail and history responses are tied to the selected device and request, so
  delayed responses cannot appear on a different device.
- Null metrics remain gaps and do not resolve or raise threshold alerts. Failed
  polls cannot contribute numeric samples. Concurrent ingests serialize per device,
  and alert emails are sent only after commit.
- First failed contact is offline, rather than pending forever. Older measurements
  are identified in the UI when the device is not online.
- Polling uses at most eight threads, GET batches of 16 OIDs and result uploads in
  batches of 25 devices. This limits data loss if an agent task times out.
- SNMP request IDs and response error status are checked. Individual polling supports
  IPv4/IPv6 via address resolution; subnet scanning explicitly supports IPv4 only.
- Unsupported optional printer supply/tray trees do not discard working base data.
- Ports, hosts, community arguments, metric names/counts and threshold ordering are
  validated. Probe error output is redacted before returning or auditing.
- Monthly page counts detect resets inside a month and omit deltas across missing
  months. Counts are observed counter differences, not billing guarantees.

## Verification

Run `python manage.py test qdt_snmp qdt_reports` with isolated PostgreSQL settings.
Run `python qdt_snmp/probe/snmp_probe.py --selftest` for the standalone codec test.
Tests mock device access, task dispatch and mail; real hardware compatibility still
needs verification on the target site's devices.


Current verification: 88 combined SNMP/reporting backend tests passed, along with
the standalone probe self-test, frontend ESLint and production build. Browser
fixtures verified delayed device-response isolation and scan handover with a
non-default community and port. No customer subnet or real SNMP device was scanned.


## Switches / UniFi USW

Select device type **Switch**; the **Ubiquiti UniFi USW – automatische Ports**
preset uses the same automatic IF-MIB discovery as other standard switches.
USW / UniFi Switch descriptions are recognized by subnet discovery. No model
whitelist is used. Existing manual metric maps remain authoritative for scalar metrics.

The site probe reads SNMPv2c IF-MIB / ifXTable using GETBULK: discovered ifIndex,
name, alias, type, admin/link state, speed, Counter64 byte totals and error/discard
counters. Physical, VLAN, LAG and other logical interfaces remain distinguishable
by their reported type; interface indices are not assumed to be front-panel ports.
Counter64 values stay decimal strings throughout storage and display.

POWER-ETHERNET-MIB optionally supplies PSE group/port detection status and group
consumption in watts. PSE indices are displayed separately; no fabricated mapping
to ifIndex or vendor-specific per-port watts. Missing values mean unknown.
The latest bounded snapshot (256 entries/table, 40-second optional query budget)
appears in the switch view and linked inventory device report. It is not traffic
rate history. Counters can reset on reboot or wrap. Partial snapshots and their
receipt time are displayed explicitly. No alarms are generated for unused ports.

SNMP must be enabled and UDP 161 reachable from the assigned probe. This poller
uses v2c, not v3. Ubiquiti documents exceptions for USW Flex and Ultra:
https://help.ui.com/hc/en-us/articles/33502980942615-SNMP-Monitoring-in-UniFi-Network
Standard PoE semantics: https://www.rfc-editor.org/rfc/rfc3621
No physical USW hardware was available for validation of this release.

After deploying, refresh the existing managed script with
`qdt_snmp.provisioning.ensure_script()`; scheduled tasks read that shared script.
No site credentials need rotation. Offline checks:
`python qdt_snmp/test_switches.py` and Django `test qdt_snmp qdt_inventory qdt_reports`.
