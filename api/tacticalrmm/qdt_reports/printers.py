"""Read-only printer inventory and measured counter differences."""

from qdt_snmp.alerting import severity_for, thresholds_for
from qdt_snmp.models import SnmpAlert, SnmpDevice, SnmpReading
from django.db.models import Q

from .topics import asset_details, inventory_value, number


def build_printer_report(client, sites, filters, generated_at, since):
    from qdt_inventory.models import Asset
    devices = list(SnmpDevice.objects.filter(site__in=sites, device_type="printer")
                   .select_related("site").order_by("name", "pk"))
    ids = [device.pk for device in devices]
    assets = {asset.snmp_device_id: asset for asset in Asset.objects.filter(snmp_device_id__in=ids).select_related("profile")}
    readings = SnmpReading.objects.filter(device_id__in=ids, timestamp__lte=generated_at)
    latest = {}
    for reading in readings.order_by("device_id", "metric", "-timestamp", "-pk").distinct("device_id", "metric"):
        latest.setdefault(reading.device_id, {})[reading.metric] = reading

    # Stream counter samples; a reset anywhere in the interval invalidates its difference.
    counters = {}
    levels = {}
    for reading in readings.filter(Q(metric__startswith="pages.") | Q(metric__startswith="supply."), timestamp__gte=since).order_by("timestamp", "pk").iterator():
        key = (reading.device_id, reading.metric)
        value = number(reading.value)
        if reading.metric.startswith("supply."):
            state = levels.setdefault(key, {"first": None, "last": None, "min": None, "max": None,
                                           "count": 0, "rises": 0, "invalid": 0, "previous": None})
            if value is None or not 0 <= value <= 100:
                state["invalid"] += 1
                state["previous"] = None
                continue
            state["first"] = state["first"] or reading
            state["last"] = reading
            state["min"] = value if state["min"] is None else min(value, state["min"])
            state["max"] = value if state["max"] is None else max(value, state["max"])
            state["count"] += 1
            if state["previous"] is not None and value > state["previous"]:
                state["rises"] += 1
            state["previous"] = value
            continue
        state = counters.setdefault(key, {"first": reading, "last": reading, "previous": None,
                                          "count": 0, "invalid": False, "reset": False})
        state["count"] += 1
        state["last"] = reading
        if value is None or value < 0:
            state["invalid"] = True
            continue
        if state["previous"] is not None and value < state["previous"]:
            state["reset"] = True
        state["previous"] = value

    rows, actions, device_rows = [], [], []
    volume, measured, missing, attention = 0, 0, 0, set()
    stale_devices = set()
    for device in devices:
        def add(section, label, value, timestamp=None):
            rows.append([device.name, device.site.name, device.ip, section, label,
                         inventory_value(value), timestamp.isoformat() if timestamp else "–"])

        device_rows.append({"device_id": device.pk, "name": device.name, "site_id": device.site_id})
        asset = assets.get(device.pk)
        if asset and asset.site_id == device.site_id and (not asset.profile or asset.profile.client_id == client.pk):
            for label, value in asset_details(asset):
                add("Geräteakte", label, value)
        for label, value in [
            ("Modell", device.model_name), ("Seriennummer", device.serial),
            ("Beschreibung", device.description),
            ("Status", {"online": "Online", "offline": "Offline", "pending": "Noch nicht abgefragt"}[device.status]),
            ("Abfrage aktiviert", "Ja" if device.enabled else "Nein"),
        ]:
            add("Drucker", label, value, device.last_seen)
        samples = latest.get(device.pk, {})
        configured = device.metric_map if isinstance(device.metric_map, dict) else {}
        metrics = sorted(set(samples) | set(configured) | {"pages.total"})
        if not any(key.startswith("supply.") for key in metrics):
            add("Füllstände / Verschleiß", "Verbrauchsmaterial und Verschleißteile", "Keine Messwerte gemeldet")
        if not samples:
            missing += 1
        for metric in metrics:
            reading = samples.get(metric)
            value = number(reading.value) if reading else None
            timestamp = reading.timestamp if reading else None
            mapping = configured.get(metric, {})
            percent = metric.startswith(("supply.", "tray.")) or metric.endswith(".percent") or (
                isinstance(mapping, dict) and bool(mapping.get("max_oid")))
            counter = metric.startswith("pages.")
            if percent and (value is None or not 0 <= value <= 100):
                value = None
            if counter and (value is None or value < 0):
                value = None
            section = "Füllstände / Verschleiß" if percent else "Zählerstände" if counter else "Weitere SNMP-Werte"
            add(section, metric, f"{value:g} %" if percent and value is not None else value, timestamp)
            stale = timestamp is not None and (generated_at - timestamp).total_seconds() > device.offline_minutes * 60
            if stale:
                stale_devices.add(device.pk)
                add("Datenqualität", metric, "Veraltet: Messwert älter als das konfigurierte Offline-Intervall", timestamp)
            trend = levels.get((device.pk, metric))
            if trend:
                add("Füllstandsverlauf", f"{metric}: gültige / ungültige Messungen", f"{trend['count']} / {trend['invalid']}")
                if trend["count"]:
                    add("Füllstandsverlauf", f"{metric}: Minimum / Maximum", f"{trend['min']:g} % / {trend['max']:g} %")
                if trend["count"] >= 2 and trend["last"].timestamp > trend["first"].timestamp:
                    add("Füllstandsverlauf", f"{metric}: Messintervall", f"{trend['first'].timestamp.isoformat()} bis {trend['last'].timestamp.isoformat()}")
                    add("Füllstandsverlauf", f"{metric}: Nettoänderung (Prozentpunkte)", trend["last"].value - trend["first"].value)
                    add("Füllstandsverlauf", f"{metric}: beobachtete Anstiege", trend["rises"])
            spec = thresholds_for(device, metric)
            severity = severity_for(value, spec) if value is not None and spec else None
            if severity:
                attention.add(device.pk)
                actions.append({"count": 1, "severity": "negative" if severity == "error" else "warning",
                                "title": f"{device.name}: {metric}",
                                "text": f"Gemeldeter Wert {value:g}; Gerätegrenzwert erreicht. Messzeitpunkt: {timestamp.isoformat()}. Material bzw. Wartung prüfen."})
            if not counter:
                continue
            state = counters.get((device.pk, metric))
            delta = None
            detail = "Nicht berechenbar: mindestens zwei gültige Zählerstände im Zeitraum erforderlich."
            if state:
                if state["reset"]:
                    detail = "Nicht berechenbar: Zählerrücksetzung im Messintervall."
                elif state["invalid"]:
                    detail = "Nicht berechenbar: ungültige oder fehlende Zählerwerte im Messintervall."
                elif state["count"] >= 2 and state["last"].timestamp > state["first"].timestamp:
                    delta = state["last"].value - state["first"].value
                    detail = f"{delta:g} (Zählerdifferenz)"
                    days = (state["last"].timestamp - state["first"].timestamp).total_seconds() / 86400
                    add("Druckleistung", f"{metric}: Zählereinheiten je gemessenem Tag", round(delta / days, 2))
                add("Druckvolumen", f"{metric}: Messintervall",
                    f'{state["first"].timestamp.isoformat()} bis {state["last"].timestamp.isoformat()}')
            add("Druckvolumen", metric, detail)
            if metric == "pages.total" and delta is not None:
                volume += delta
                measured += 1

    alerts = list(SnmpAlert.objects.filter(device_id__in=ids).select_related("device").order_by("-created_time", "pk"))
    metrics = [
        ("total_printers", "SNMP-Drucker", len(devices)),
        ("printers_online", "Online", sum(d.status == "online" for d in devices)),
        ("printers_attention", "Drucker mit Grenzwertverletzung", len(attention)),
        ("printers_without_readings", "Drucker ohne Messwerte", missing),
        ("printers_stale_readings", "Drucker mit veralteten Messwerten", len(stale_devices)),
        ("printed_pages_measured", "Druckvolumen aus auswertbaren Gesamtzählern", volume),
        ("printers_with_volume", "Drucker mit berechenbarem Druckvolumen", measured),
        ("printers_without_volume", "Drucker ohne berechenbares Druckvolumen", len(devices) - measured),
    ]
    return {
        "client": {"id": client.pk, "name": client.name}, "generated_at": generated_at,
        "site_scope": list(sites.order_by("pk").values("id", "name")), "filters": filters,
        "patch_since": since, "patch_lookback_days": filters["patch_days"],
        "summary": {**{key: value for key, _, value in metrics}, "open_alerts": len(alerts)},
        "agents": [], "devices": device_rows,
        "alerts": [{"id": a.pk, "agent_id": f"snmp:{a.device_id}", "hostname": a.device.name,
                    "severity": a.severity, "message": f"{a.device.name}: {a.metric}",
                    "alert_time": a.created_time} for a in alerts[:500]],
        "alerts_truncated": len(alerts) > 500,
        "topic": {
            "table_title": "Drucker – Füllstände, Druckvolumen und Verschleiß",
            "headers": ["Drucker", "Standort", "IP", "Bereich", "Merkmal", "Wert", "Messzeitpunkt"],
            "rows": rows, "actions": actions,
            "metrics": [{"key": key, "label": label, "value": value} for key, label, value in metrics],
            "notes": [
                f"Auswertungszeitraum: {since.isoformat()} bis {generated_at.isoformat()} ({filters['patch_days']} Tage). Kunden- und Standortfilter gelten für SNMP-Drucker; der Rechner-Gerätetypfilter gilt hier nicht.",
                "Druckvolumen ist die Differenz zwischen erstem und letztem Zählerstand im angezeigten Messintervall innerhalb des Zeitraums. Nicht abgedeckte Randzeiten werden nicht hochgerechnet. Rücksetzungen oder ungültige Werte verhindern die Berechnung.",
                "Gesamtdruckvolumen summiert ausschließlich berechenbare pages.total-Zähler; Detailzähler werden nicht zusätzlich addiert. Fehlende Werte sind kein Nullverbrauch. Zählereinheiten hängen von der SNMP-Konfiguration des Druckers ab.",
                "Füllstände und Verschleiß sind zuletzt gemeldete SNMP-Werte mit Messzeitpunkt, kein Live-Scan. Trommel, Fixierer, Transferband und Wartungskit erscheinen, soweit als Metrik erfasst. Prozentwerte sind gemeldete Pegel; Restlebensdauer oder Behälterfüllung hängt vom Bauteil ab.",
                "Toner-/Tintenverbrauch und Restreichweite werden aus Füllständen nicht geschätzt: Materialwechsel und Nachfüllungen lassen sich daraus nicht zuverlässig bestimmen. Grenzwerte entsprechen der Gerätekonfiguration.",
                "Füllstandsverläufe zeigen Minimum, Maximum, Nettoänderung und Anstiege zwischen aufeinanderfolgenden gültigen Messwerten. Anstiege können Wechsel, Nachfüllung oder Messschwankung bedeuten. Ungültige Messungen werden gezählt und unterbrechen die Anstiegserkennung. Druckleistung je Tag bezieht sich ausschließlich auf das tatsächliche Messintervall, nicht auf eine Prognose.",
            ],
            "empty_message": "Keine SNMP-Drucker im ausgewählten Kunden/Standort vorhanden.",
        },
    }
