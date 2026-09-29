"""Topic tables shared by the preview, CSV, archive and email renderer."""

import math


TOPICS = {"software", "low_ram", "low_disk", "reboots", "offline"}
MAX_SOFTWARE_ROWS = 5000


def number(value):
    if isinstance(value, bool) or not isinstance(value, (int, float, str)):
        return None
    try:
        result = float(value)
        return result if math.isfinite(result) else None
    except (ValueError, OverflowError):
        return None


def text(value):
    return str(value) if isinstance(value, (str, int, float)) else "–"


def wmi_records(value):
    """Accept both agent WMI layouts: rows of objects or rows of key/value objects."""
    if not isinstance(value, list):
        return []
    return [row if isinstance(row, dict) else {
        key: value for item in row if isinstance(item, dict)
        for key, value in item.items()
    } for row in value if isinstance(row, (dict, list))]


def inventory_value(value):
    if isinstance(value, (list, tuple)):
        return "; ".join(inventory_value(item) for item in value) or "Unbekannt"
    if value is None or value == "" or isinstance(value, dict):
        return "Unbekannt"
    result = text(value)
    if result.lower().startswith(("unknown ", "error getting ", "graphics info requires")):
        return "Unbekannt"
    return result


def asset_details(asset):
    """Explicitly maintained inventory fields, separate from detected hardware."""
    values = [("Inventarnummer", asset.inventory_number), ("Gepflegter Name", asset.name),
              ("Profil", asset.profile.name if asset.profile else None), ("Lebenszyklus", asset.state),
              ("Raum / Rack", asset.location), ("Verantwortlich", asset.assigned_to),
              ("Lieferant", asset.supplier), ("Kaufdatum", asset.purchase_date),
              ("Garantieende", asset.warranty_until), ("Wartung fällig", asset.maintenance_due),
              ("Dokumentation", asset.documentation_url), ("Notizen", asset.notes)]
    attributes = {**(asset.profile.defaults if asset.profile else {}), **asset.attributes}
    return [(label, str(value) if value is not None else None) for label, value in values] + list(attributes.items())


def build_inventory(agents, config=None, *, include_assets=True):
    from qdt_inventory.models import Asset
    config = config or {}
    rows = []
    device_groups = []
    actions = []
    low_ram, low_disk = set(), set()
    membership = {True: 0, False: 0, None: 0}
    assets = {asset.agent_id: asset for asset in Asset.objects.filter(agent__in=agents).select_related("profile")} if include_assets else {}
    for agent in agents:
        group = {"agent_id": agent.agent_id, "name": agent.hostname, "site": agent.site.name, "row_start": len(rows), "row_count": 0}
        device_groups.append(group)
        def add(section, label, value):
            group["row_count"] += 1
            rows.append([agent.hostname, agent.site.name, section, label, inventory_value(value)])

        asset = assets.get(agent.pk)
        if asset and asset.site_id == agent.site_id and (not asset.profile or asset.profile.client_id == agent.site.client_id):
            for label, value in asset_details(asset):
                add("Geräteakte", label, value)
        wmi = agent.wmi_detail if isinstance(agent.wmi_detail, dict) else {}
        systems = wmi_records(wmi.get("comp_sys"))
        system = systems[0] if systems else {}
        joined = system.get("PartOfDomain")
        joined = joined if type(joined) is bool else None
        membership[joined] += 1
        for label, value in [
            ("Rechnername", agent.hostname),
            ("Beschreibung", agent.description),
            ("Gerätetyp", "Server" if agent.monitoring_type == "server" else "Arbeitsplatz"),
            ("Betriebssystem", agent.operating_system),
            ("Plattform / Architektur", f"{agent.plat} / {agent.goarch}"),
            ("Status", {"online": "Online", "offline": "Offline", "overdue": "Überfällig"}.get(agent.status)),
            ("Zuletzt gesehen", agent.last_seen.isoformat() if agent.last_seen else None),
            ("Agent-Version", agent.version),
            ("Zeitzone", agent.time_zone),
            ("Letzte Patchinstallation", agent.patches_last_installed.isoformat() if agent.patches_last_installed else None),
            ("Angemeldeter Benutzer", agent.logged_in_username),
            ("Zuletzt angemeldeter Benutzer", agent.last_logged_in_user),
            ("Neustart erforderlich", "Ja" if agent.needs_reboot else "Nein"),
            ("Wartungsmodus", "Ja" if agent.maintenance_mode else "Nein"),
        ]:
            add("System", label, value)
        add("Netzwerk", "Öffentliche IP", agent.public_ip)
        add("Netzwerk", "Domänenmitglied", {True: "Ja", False: "Nein", None: "Unbekannt"}[joined])
        add("Netzwerk", "Domäne", system.get("Domain") if joined is True else None)
        add("Netzwerk", "Arbeitsgruppe", (system.get("Workgroup") or system.get("Domain")) if joined is False else None)
        networks = wmi_records(wmi.get("network_config"))
        if agent.is_posix:
            add("Netzwerk", "Lokale IP-Adressen", wmi.get("local_ips"))
        elif not networks:
            add("Netzwerk", "Lokale IP-Adressen", None)
        for index, network in enumerate(networks, 1):
            section = f"Netzwerkadapter {index}"
            for label, key in [("Adapter", "Description"), ("IP-Adressen", "IPAddress"),
                               ("Subnetze", "IPSubnet"), ("MAC-Adresse", "MACAddress"),
                               ("Gateway", "DefaultIPGateway"), ("DNS-Server", "DNSServerSearchOrder"),
                               ("DNS-Suffix", "DNSDomain"), ("DHCP-Server", "DHCPServer")]:
                add(section, label, network.get(key))
            dhcp = network.get("DHCPEnabled")
            add(section, "DHCP", ("Ja" if dhcp else "Nein") if type(dhcp) is bool else None)
        ram = number(agent.total_ram)
        if ram is not None and 0 < ram < config.get("ram_below_gb", 8):
            low_ram.add(agent.pk)
            actions.append({"count": 1, "severity": "warning", "title": f"{agent.hostname}: RAM prüfen",
                            "text": f"{ram:g} GB installiert; Grenze {config.get('ram_below_gb', 8)} GB. Anwendungsbedarf und Erweiterung prüfen."})
        for label, value in [("Hersteller / Modell", agent.make_model),
                             ("Seriennummer", agent.serial_number), ("CPU", agent.cpu_model),
                             ("Grafik", agent.graphics),
                             ("Installierter RAM (GB)", ram if ram is not None and ram > 0 else None)]:
            add("Hardware", label, value)
        for key, title, fields in [
            ("cpu", "Prozessor", [("Name", "Name"), ("Hersteller", "Manufacturer"), ("Sockel", "SocketDesignation"),
                ("Kerne", "NumberOfCores"), ("Logische Prozessoren", "NumberOfLogicalProcessors"),
                ("Maximaler Takt (MHz)", "MaxClockSpeed"), ("L2-Cache (KiB)", "L2CacheSize"), ("L3-Cache (KiB)", "L3CacheSize")]),
            ("comp_sys", "Systemdetails", [("Hersteller", "Manufacturer"), ("Modell", "Model"),
                ("Systemtyp", "SystemType"), ("Physische Prozessoren", "NumberOfProcessors"), ("Logische Prozessoren", "NumberOfLogicalProcessors")]),
            ("comp_sys_prod", "Systemidentität", [("UUID", "UUID"), ("Produkt", "Name"), ("Hersteller", "Vendor"), ("Version", "Version")]),
            ("graphics", "Grafikadapter", [("Name", "Name"), ("Treiber-Version", "DriverVersion"),
                ("Treiber-Datum (Rohwert)", "DriverDate"), ("Horizontale Auflösung", "CurrentHorizontalResolution"),
                ("Vertikale Auflösung", "CurrentVerticalResolution")]),
            ("bios", "BIOS", [("Hersteller", "Manufacturer"), ("Version", "SMBIOSBIOSVersion"), ("Veröffentlichung (Rohwert)", "ReleaseDate")]),
            ("base_board", "Mainboard", [("Hersteller", "Manufacturer"), ("Produkt", "Product"), ("Seriennummer", "SerialNumber")]),
            ("os", "Betriebssystemdetails", [("Version", "Version"), ("Build", "BuildNumber"), ("Installation (Rohwert)", "InstallDate"),
                ("Letzter Start (Rohwert)", "LastBootUpTime"), ("Inventar-Systemzeit (Rohwert)", "LocalDateTime"), ("Systemlaufwerk", "SystemDrive")]),
            ("mem", "RAM-Modul", [("Steckplatz", "DeviceLocator"), ("Bank", "BankLabel"), ("Hersteller", "Manufacturer"),
                ("Teilenummer", "PartNumber"), ("Seriennummer", "SerialNumber"), ("Nenntakt (MHz)", "Speed"), ("Konfigurierter Takt (MHz)", "ConfiguredClockSpeed")]),
            ("disk", "Datenträgerdetails", [("Modell", "Model"), ("Seriennummer", "SerialNumber"), ("Firmware", "FirmwareRevision"),
                ("Schnittstelle", "InterfaceType"), ("Medientyp", "MediaType"), ("Gemeldeter Status", "Status")]),
            ("network_adapter", "Netzwerkhardware", [("Name", "Name"), ("Verbindung", "NetConnectionID"), ("MAC-Adresse", "MACAddress"), ("Hersteller", "Manufacturer")]),
        ]:
            records = wmi_records(wmi.get(key))
            for index, record in enumerate(records, 1):
                section = f"{title} {index}"
                for label, field in fields:
                    add(section, label, record.get(field))
                if key == "mem":
                    capacity = number(record.get("Capacity"))
                    add(section, "Kapazität (GiB)", round(capacity / 1024 ** 3, 2) if capacity is not None and capacity > 0 else None)
                if key == "network_adapter":
                    speed = number(record.get("Speed"))
                    add(section, "Gemeldete Geschwindigkeit (Mbit/s)", speed / 1_000_000 if speed is not None and speed > 0 else None)
                if key == "os":
                    total, free = number(record.get("TotalVisibleMemorySize")), number(record.get("FreePhysicalMemory"))
                    valid = total is not None and total > 0 and free is not None and 0 <= free <= total
                    add(section, "RAM frei beim Inventarscan (GiB)", round(free / 1024 ** 2, 2) if valid else None)
                    add(section, "RAM belegt beim Inventarscan (%)", round(100 * (total - free) / total, 2) if valid else None)
        physical = agent.physical_disks
        if not isinstance(physical, (list, tuple)) or not physical:
            physical = [None]
        for index, disk in enumerate(physical, 1):
            if isinstance(disk, dict):
                # POSIX hardware inventories use structured disk descriptions.
                disk = "; ".join(f"{key}: {inventory_value(disk[key])}"
                                 for key in ("device", "name", "model", "size", "type", "serial") if key in disk)
            add("Hardware", f"Physischer Datenträger {index}", disk)
        disks = agent.disks
        if isinstance(disks, dict):
            disks = list(disks.values())
        if not isinstance(disks, list) or not disks:
            add("Laufwerke", "Laufwerksdaten", None)
        else:
            for index, disk in enumerate(disks, 1):
                disk = disk if isinstance(disk, dict) else {}
                section = f"Laufwerk {index}"
                for label, key in [("Laufwerk", "device"), ("Dateisystem", "fstype"),
                                   ("Gesamtgröße", "total"), ("Freier Speicher", "free"),
                                   ("Belegter Speicher", "used")]:
                    add(section, label, disk.get(key))
                used = number(disk.get("percent"))
                valid = used is not None and 0 <= used <= 100
                add(section, "Belegt (%)", used if valid else None)
                add(section, "Frei (%)", round(100 - used, 2) if valid else None)
                if valid and 100 - used < config.get("disk_free_below_percent", 10):
                    low_disk.add(agent.pk)
                    actions.append({"count": 1, "severity": "warning", "title": f"{agent.hostname}: {inventory_value(disk.get('device'))} Speicherplatz prüfen",
                                    "text": f"{100 - used:g} % frei; Grenze {config.get('disk_free_below_percent', 10)} %. Bereinigung oder Kapazitätserweiterung einplanen."})
    return {
        "table_title": "Rechnerinventar – System, Netzwerk und Hardware",
        "device_groups": device_groups,
        "headers": ["Gerät", "Standort", "Bereich", "Merkmal", "Wert"],
        "rows": rows,
        "metrics": [
            {"key": "total_agents", "label": "Geräte im Umfang", "value": len(agents)},
            {"key": "domain_joined", "label": "Domänenmitglieder", "value": membership[True]},
            {"key": "not_domain_joined", "label": "Ohne Domänenmitgliedschaft", "value": membership[False]},
            {"key": "domain_unknown", "label": "Domänenstatus unbekannt", "value": membership[None]},
            {"key": "inventory_low_ram", "label": "Geräte unter RAM-Grenze", "value": len(low_ram)},
            {"key": "inventory_low_disk", "label": "Geräte mit knappem Laufwerksspeicher", "value": len(low_disk)},
        ],
        "notes": [
            "Zuletzt gemeldetes Rechnerinventar, kein Live-Scan. Der letzte Agent-Kontakt ist kein Inventarzeitstempel.",
            "RAM ist die installierte Kapazität in den GB-Einheiten des Agenten, keine aktuelle Speicherauslastung. Laufwerksgrößen stammen vom Agenten.",
            "RAM-Auslastung aus WMI ist eine historische Momentaufnahme beim Inventarscan. BIOS-, Installations- und Startdaten bleiben im gemeldeten Datumsformat. Datenträgerstatus ist keine SMART-Gesundheitsprüfung; aus BIOS-Daten wird kein Gerätealter abgeleitet.",
            "Domänenmitgliedschaft basiert auf dem gemeldeten Windows-Status PartOfDomain. Fehlende Daten (auch bei Linux/macOS) bedeuten Unbekannt, nicht Nein. Eine Entra-ID-Anbindung wird damit nicht ermittelt.",
        ],
        "actions": actions,
        "empty_message": "Keine Geräte vorhanden.",
    }


def build_topic(config, agents):
    template = config.get("template")
    if template == "inventory":
        return build_inventory(list(agents), config)
    if template not in TOPICS:
        return None
    agents = list(agents)
    rows, notes, metrics, actions = [], [], [], []
    unknown = set()
    affected = set()
    headers = ["Gerät", "Standort"]
    title = ""
    limit = 0
    for agent in agents:
        base = [agent.hostname, agent.site.name]
        if template == "software":
            inventories = list(agent.installedsoftware_set.all())
            if not inventories:
                unknown.add(agent.pk)
            for inventory in inventories:
                if not isinstance(inventory.software, list) or not inventory.software:
                    unknown.add(agent.pk)
                    continue
                for item in inventory.software:
                    if not isinstance(item, dict) or not isinstance(item.get("name"), str):
                        unknown.add(agent.pk)
                        continue
                    if config.get("software_query", "").casefold() not in item["name"].casefold():
                        continue
                    affected.add(agent.pk)
                    limit += 1
                    # ponytail: cap exported rows at 5000; add paged exports if larger inventories are needed.
                    if len(rows) < MAX_SOFTWARE_ROWS:
                        rows.append(base + [item["name"], text(item.get("version")),
                                            text(item.get("publisher")), text(item.get("install_date"))])
        elif template == "low_ram":
            ram = number(agent.total_ram)
            if ram is None or ram <= 0:
                unknown.add(agent.pk)
            elif ram < config.get("ram_below_gb", 8):
                affected.add(agent.pk)
                rows.append(base + [ram, agent.operating_system or "–"])
        elif template == "low_disk":
            disks = agent.disks
            if isinstance(disks, dict):
                disks = list(disks.values())
            if not isinstance(disks, list) or not disks:
                unknown.add(agent.pk)
                continue
            for disk in disks:
                used = number(disk.get("percent")) if isinstance(disk, dict) else None
                if used is None or not 0 <= used <= 100:
                    unknown.add(agent.pk)
                    continue
                free = 100 - used
                if free < config.get("disk_free_below_percent", 10):
                    affected.add(agent.pk)
                    rows.append(base + [text(disk.get("device")), round(free, 2),
                                        text(disk.get("free")), text(disk.get("total"))])
        elif template == "reboots" and agent.needs_reboot:
            affected.add(agent.pk)
            rows.append(base + [agent.operating_system or "–", text(agent.last_seen.isoformat() if agent.last_seen else None)])
        elif template == "offline" and agent.status in ("offline", "overdue"):
            affected.add(agent.pk)
            rows.append(base + ["Überfällig" if agent.status == "overdue" else "Offline",
                                text(agent.last_seen.isoformat() if agent.last_seen else None)])

    if template == "software":
        title = "Installierte Software"
        headers += ["Software", "Version", "Hersteller", "Installationsdatum"]
        rows.sort(key=lambda r: (r[2].casefold(), r[3].casefold(), r[0].casefold()))
        metrics += [("software_installations", "Installationen (Treffer)", limit),
                    ("software_devices", "Geräte mit Treffern", len(affected))]
        notes.append("Software aus dem zuletzt gemeldeten Inventar. Eine leere oder fehlende Liste beweist nicht, dass keine Software installiert ist.")
        if config.get("software_query"):
            notes.append("Softwarename enthält: " + config["software_query"])
        if limit > MAX_SOFTWARE_ROWS:
            notes.append(f"Anzeige, CSV, PDF und E-Mail enthalten nur {MAX_SOFTWARE_ROWS} von {limit} Treffern. Bitte Softwarefilter, Standort oder Gerätetyp eingrenzen.")
    elif template == "low_ram":
        title = "Geräte mit wenig RAM"
        headers += ["Installierter RAM (GB)", "Betriebssystem"]
        rows.sort(key=lambda r: (r[2], r[0]))
        metrics.append(("low_ram", "Geräte unter RAM-Grenze", len(affected)))
        notes.append(f"Installierter RAM unter {config.get('ram_below_gb', 8)} GB. Dies ist die gemeldete Gesamtkapazität, keine Messung des aktuell freien RAM.")
        actions.append(("RAM-Ausstattung prüfen", "Anwendungsbedarf prüfen und bei Bedarf RAM erweitern."))
    elif template == "low_disk":
        title = "Laufwerke mit wenig freiem Speicher"
        headers += ["Laufwerk", "Frei (%)", "Freier Speicher", "Gesamtgröße"]
        rows.sort(key=lambda r: (r[3], r[0], r[2]))
        metrics += [("low_disk_devices", "Betroffene Geräte", len(affected)),
                    ("low_disk_volumes", "Laufwerke unter Grenze", len(rows))]
        notes.append(f"Weniger als {config.get('disk_free_below_percent', 10)} % frei, berechnet aus der gemeldeten Belegung. Größenangaben stammen vom Agenten.")
        actions.append(("Speicherplatz freigeben", "Große Dateien, Protokolle und Aufbewahrungsfristen prüfen; bei Bedarf Kapazität erweitern."))
    elif template == "reboots":
        title = "Geräte mit ausstehendem Neustart"
        headers += ["Betriebssystem", "Zuletzt gesehen"]
        metrics.append(("needs_reboot", "Neustart erforderlich", len(affected)))
        actions.append(("Neustarts einplanen", "Wartungsfenster mit Anwendern abstimmen und Neustart anschließend prüfen."))
    else:
        title = "Offline- und überfällige Geräte"
        headers += ["Status", "Zuletzt gesehen"]
        metrics.append(("unreachable_devices", "Nicht erreichbare Geräte", len(affected)))
        notes.append("Aktueller Agent-Status; keine Aussage über Ausfalldauer oder Verfügbarkeit.")
        actions.append(("Erreichbarkeit prüfen", "Geplante Abschaltungen abgleichen sowie Netzwerk und Agent-Dienst prüfen."))
    if template in ("software", "low_ram", "low_disk"):
        metrics.append(("inventory_unknown", "Geräte mit fehlenden/ungültigen Daten", len(unknown)))
        notes.append("Inventardaten können älter als der Bericht sein. Fehlende Werte werden nicht als unauffällig bewertet.")
    return {
        "table_title": title, "headers": headers, "rows": rows,
        "metrics": [{"key": key, "label": label, "value": value}
                    for key, label, value in [("total_agents", "Geräte im Umfang", len(agents))] + metrics],
        "notes": notes,
        "actions": [{"count": len(affected), "title": title, "text": detail, "severity": "warning"}
                    for title, detail in actions if affected],
        "empty_message": "Keine Treffer in den vorliegenden Daten. Fehlende Inventardaten bitte anhand der Kennzahlen prüfen.",
    }
