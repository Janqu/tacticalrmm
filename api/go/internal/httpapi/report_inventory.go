package httpapi

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func reportWMIRecords(value any) []map[string]any {
	list, _ := value.([]any)
	rows := []map[string]any{}
	for _, item := range list {
		switch item := item.(type) {
		case map[string]any:
			rows = append(rows, item)
		case []any:
			row := map[string]any{}
			for _, part := range item {
				if fields, ok := part.(map[string]any); ok {
					for key, value := range fields {
						row[key] = value
					}
				}
			}
			rows = append(rows, row)
		}
	}
	return rows
}

func reportRound(value float64) float64 {
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(value, 'f', 2, 64), 64)
	return rounded
}

func buildInventoryReportTopic(db *gorm.DB, clientID int64, agents []healthReportAgent, config fiber.Map, now time.Time) (*reportTopic, error) {
	groups := []fiber.Map{}
	topic := &reportTopic{TableTitle: "Rechnerinventar – System, Netzwerk und Hardware", Headers: []string{"Gerät", "Standort", "Bereich", "Merkmal", "Wert"}, Rows: [][]any{}, Actions: []fiber.Map{}, DeviceGroups: &groups, EmptyMessage: "Keine Geräte vorhanden.", Notes: []string{
		"Zuletzt gemeldetes Rechnerinventar, kein Live-Scan. Der letzte Agent-Kontakt ist kein Inventarzeitstempel.",
		"RAM ist die installierte Kapazität in den GB-Einheiten des Agenten, keine aktuelle Speicherauslastung. Laufwerksgrößen stammen vom Agenten.",
		"RAM-Auslastung aus WMI ist eine historische Momentaufnahme beim Inventarscan. BIOS-, Installations- und Startdaten bleiben im gemeldeten Datumsformat. Datenträgerstatus ist keine SMART-Gesundheitsprüfung; aus BIOS-Daten wird kein Gerätealter abgeleitet.",
		"Domänenmitgliedschaft basiert auf dem gemeldeten Windows-Status PartOfDomain. Fehlende Daten (auch bei Linux/macOS) bedeuten Unbekannt, nicht Nein. Eine Entra-ID-Anbindung wird damit nicht ermittelt.",
	}}
	sites := map[int64]int64{}
	ids := []int64{}
	for _, agent := range agents {
		sites[agent.ID] = agent.SiteID
		ids = append(ids, agent.ID)
	}
	assets := map[int64][][2]any{}
	if config["include_assets"] != false {
		var err error
		assets, err = reportAssetDetails(db, "agent_id", sites, clientID)
		if err != nil {
			return nil, err
		}
	}
	details := map[int64]map[string]any{}
	if len(ids) > 0 {
		var rows []struct{ Raw json.RawMessage }
		if err := db.Raw(`SELECT to_jsonb(a) AS raw FROM (SELECT id,description,plat,goarch,version,time_zone,patches_last_installed,logged_in_username,last_logged_in_user,maintenance_mode,public_ip,wmi_detail FROM agents_agent WHERE id IN ?) a`, ids).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			detail, err := decodeRow(row.Raw)
			if err != nil {
				return nil, err
			}
			details[int64(checkResultInt(detail["id"]))] = detail
		}
	}
	lowRAM, lowDisk := map[int64]bool{}, map[int64]bool{}
	membership := map[string]int64{"joined": 0, "not_joined": 0, "unknown": 0}
	yesNo := func(value bool) string {
		if value {
			return "Ja"
		}
		return "Nein"
	}
	general := func(value float64) string { return strconv.FormatFloat(value, 'g', 6, 64) }
	for _, agent := range agents {
		detail := details[agent.ID]
		group := fiber.Map{"agent_id": agent.AgentID, "name": agent.Hostname, "site": agent.Site, "row_start": len(topic.Rows), "row_count": 0}
		groups = append(groups, group)
		add := func(section, label string, value any) {
			group["row_count"] = group["row_count"].(int) + 1
			topic.Rows = append(topic.Rows, []any{agent.Hostname, agent.Site, section, label, reportInventoryValue(value)})
		}
		for _, field := range assets[agent.ID] {
			add("Geräteakte", field[0].(string), field[1])
		}
		wmi, _ := detail["wmi_detail"].(map[string]any)
		system := map[string]any{}
		if systems := reportWMIRecords(wmi["comp_sys"]); len(systems) > 0 {
			system = systems[0]
		}
		joined, known := system["PartOfDomain"].(bool)
		member := "Unbekannt"
		var domain, workgroup any
		if !known {
			membership["unknown"]++
		} else if joined {
			membership["joined"]++
			member = "Ja"
			domain = system["Domain"]
		} else {
			membership["not_joined"]++
			member = "Nein"
			workgroup = system["Workgroup"]
			if !pyTruthy(workgroup) {
				workgroup = system["Domain"]
			}
		}
		var lastSeen, patched, operatingSystem any
		if agent.LastSeen != nil {
			lastSeen = reportISO(*agent.LastSeen)
		}
		if agent.OperatingSystem != nil {
			operatingSystem = *agent.OperatingSystem
		}
		if stamp, ok := detail["patches_last_installed"].(string); ok {
			t, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil {
				return nil, err
			}
			patched = reportISO(t)
		}
		kind := "Arbeitsplatz"
		if agent.MonitoringType == "server" {
			kind = "Server"
		}
		status := agentStatus(&agentListRow{LastSeen: agent.LastSeen, OfflineTime: agent.OfflineTime, OverdueTime: agent.OverdueTime}, now)
		plat, _ := detail["plat"].(string)
		for _, field := range [][2]any{{"Rechnername", agent.Hostname}, {"Beschreibung", detail["description"]}, {"Gerätetyp", kind}, {"Betriebssystem", operatingSystem}, {"Plattform / Architektur", plat + " / " + pyStr(detail["goarch"])}, {"Status", map[string]string{"online": "Online", "offline": "Offline", "overdue": "Überfällig"}[status]}, {"Zuletzt gesehen", lastSeen}, {"Agent-Version", detail["version"]}, {"Zeitzone", detail["time_zone"]}, {"Letzte Patchinstallation", patched}, {"Angemeldeter Benutzer", detail["logged_in_username"]}, {"Zuletzt angemeldeter Benutzer", detail["last_logged_in_user"]}, {"Neustart erforderlich", yesNo(agent.NeedsReboot)}, {"Wartungsmodus", yesNo(detail["maintenance_mode"] == true)}} {
			add("System", field[0].(string), field[1])
		}
		for _, field := range [][2]any{{"Öffentliche IP", detail["public_ip"]}, {"Domänenmitglied", member}, {"Domäne", domain}, {"Arbeitsgruppe", workgroup}} {
			add("Netzwerk", field[0].(string), field[1])
		}
		networks := reportWMIRecords(wmi["network_config"])
		if isPosix(plat) {
			add("Netzwerk", "Lokale IP-Adressen", wmi["local_ips"])
		} else if len(networks) == 0 {
			add("Netzwerk", "Lokale IP-Adressen", nil)
		}
		for i, network := range networks {
			section := fmt.Sprintf("Netzwerkadapter %d", i+1)
			for _, field := range [][2]string{{"Adapter", "Description"}, {"IP-Adressen", "IPAddress"}, {"Subnetze", "IPSubnet"}, {"MAC-Adresse", "MACAddress"}, {"Gateway", "DefaultIPGateway"}, {"DNS-Server", "DNSServerSearchOrder"}, {"DNS-Suffix", "DNSDomain"}, {"DHCP-Server", "DHCPServer"}} {
				add(section, field[0], network[field[1]])
			}
			var dhcp any
			if enabled, ok := network["DHCPEnabled"].(bool); ok {
				dhcp = yesNo(enabled)
			}
			add(section, "DHCP", dhcp)
		}
		var ram any
		if agent.TotalRAM != nil && *agent.TotalRAM > 0 {
			ram = float64(*agent.TotalRAM)
			if *agent.TotalRAM < config["ram_below_gb"].(int64) {
				lowRAM[agent.ID] = true
				topic.Actions = append(topic.Actions, fiber.Map{"count": 1, "severity": "warning", "title": agent.Hostname + ": RAM prüfen", "text": fmt.Sprintf("%s GB installiert; Grenze %d GB. Anwendungsbedarf und Erweiterung prüfen.", general(float64(*agent.TotalRAM)), config["ram_below_gb"])})
			}
		}
		for _, field := range [][2]any{{"Hersteller / Modell", makeModel(plat, wmi)}, {"Seriennummer", serialNumber(plat, wmi)}, {"CPU", cpuModel(plat, wmi)}, {"Grafik", graphics(plat, wmi)}, {"Installierter RAM (GB)", ram}} {
			add("Hardware", field[0].(string), field[1])
		}
		for _, spec := range inventoryWMISpecs {
			for i, record := range reportWMIRecords(wmi[spec.Key]) {
				section := fmt.Sprintf("%s %d", spec.Title, i+1)
				for _, field := range spec.Fields {
					add(section, field[0], record[field[1]])
				}
				switch spec.Key {
				case "mem":
					var capacity any
					if n, ok := reportNumber(record["Capacity"]); ok && n > 0 {
						capacity = reportRound(n / (1024 * 1024 * 1024))
					}
					add(section, "Kapazität (GiB)", capacity)
				case "network_adapter":
					var speed any
					if n, ok := reportNumber(record["Speed"]); ok && n > 0 {
						speed = n / 1_000_000
					}
					add(section, "Gemeldete Geschwindigkeit (Mbit/s)", speed)
				case "os":
					total, totalOK := reportNumber(record["TotalVisibleMemorySize"])
					free, freeOK := reportNumber(record["FreePhysicalMemory"])
					var available, used any
					if totalOK && total > 0 && freeOK && free >= 0 && free <= total {
						available = reportRound(free / (1024 * 1024))
						used = reportRound(100 * (total - free) / total)
					}
					add(section, "RAM frei beim Inventarscan (GiB)", available)
					add(section, "RAM belegt beim Inventarscan (%)", used)
				}
			}
		}
		physical, _ := physicalDisks(plat, wmi).([]any)
		if len(physical) == 0 {
			physical = []any{nil}
		}
		for i, disk := range physical {
			if fields, ok := disk.(map[string]any); ok {
				parts := []string{}
				for _, key := range []string{"device", "name", "model", "size", "type", "serial"} {
					if value, ok := fields[key]; ok {
						parts = append(parts, key+": "+reportInventoryValue(value))
					}
				}
				disk = strings.Join(parts, "; ")
			}
			add("Hardware", fmt.Sprintf("Physischer Datenträger %d", i+1), disk)
		}
		disks := reportDiskRows(agent.Disks)
		if len(disks) == 0 {
			add("Laufwerke", "Laufwerksdaten", nil)
		}
		for i, item := range disks {
			disk, _ := item.(map[string]any)
			section := fmt.Sprintf("Laufwerk %d", i+1)
			for _, field := range [][2]string{{"Laufwerk", "device"}, {"Dateisystem", "fstype"}, {"Gesamtgröße", "total"}, {"Freier Speicher", "free"}, {"Belegter Speicher", "used"}} {
				add(section, field[0], disk[field[1]])
			}
			used, valid := reportNumber(disk["percent"])
			valid = valid && used >= 0 && used <= 100
			var usedValue, freeValue any
			if valid {
				usedValue = used
				freeValue = reportRound(100 - used)
			}
			add(section, "Belegt (%)", usedValue)
			add(section, "Frei (%)", freeValue)
			if valid && 100-used < float64(config["disk_free_below_percent"].(int64)) {
				lowDisk[agent.ID] = true
				topic.Actions = append(topic.Actions, fiber.Map{"count": 1, "severity": "warning", "title": agent.Hostname + ": " + reportInventoryValue(disk["device"]) + " Speicherplatz prüfen", "text": fmt.Sprintf("%s %% frei; Grenze %d %%. Bereinigung oder Kapazitätserweiterung einplanen.", general(100-used), config["disk_free_below_percent"])})
			}
		}
	}
	topic.Metrics = []reportTopicMetric{{"total_agents", "Geräte im Umfang", int64(len(agents))}, {"domain_joined", "Domänenmitglieder", membership["joined"]}, {"not_domain_joined", "Ohne Domänenmitgliedschaft", membership["not_joined"]}, {"domain_unknown", "Domänenstatus unbekannt", membership["unknown"]}, {"inventory_low_ram", "Geräte unter RAM-Grenze", int64(len(lowRAM))}, {"inventory_low_disk", "Geräte mit knappem Laufwerksspeicher", int64(len(lowDisk))}}
	return topic, nil
}

var inventoryWMISpecs = []struct {
	Key, Title string
	Fields     [][2]string
}{
	{"cpu", "Prozessor", [][2]string{{"Name", "Name"}, {"Hersteller", "Manufacturer"}, {"Sockel", "SocketDesignation"}, {"Kerne", "NumberOfCores"}, {"Logische Prozessoren", "NumberOfLogicalProcessors"}, {"Maximaler Takt (MHz)", "MaxClockSpeed"}, {"L2-Cache (KiB)", "L2CacheSize"}, {"L3-Cache (KiB)", "L3CacheSize"}}},
	{"comp_sys", "Systemdetails", [][2]string{{"Hersteller", "Manufacturer"}, {"Modell", "Model"}, {"Systemtyp", "SystemType"}, {"Physische Prozessoren", "NumberOfProcessors"}, {"Logische Prozessoren", "NumberOfLogicalProcessors"}}},
	{"comp_sys_prod", "Systemidentität", [][2]string{{"UUID", "UUID"}, {"Produkt", "Name"}, {"Hersteller", "Vendor"}, {"Version", "Version"}}},
	{"graphics", "Grafikadapter", [][2]string{{"Name", "Name"}, {"Treiber-Version", "DriverVersion"}, {"Treiber-Datum (Rohwert)", "DriverDate"}, {"Horizontale Auflösung", "CurrentHorizontalResolution"}, {"Vertikale Auflösung", "CurrentVerticalResolution"}}},
	{"bios", "BIOS", [][2]string{{"Hersteller", "Manufacturer"}, {"Version", "SMBIOSBIOSVersion"}, {"Veröffentlichung (Rohwert)", "ReleaseDate"}}},
	{"base_board", "Mainboard", [][2]string{{"Hersteller", "Manufacturer"}, {"Produkt", "Product"}, {"Seriennummer", "SerialNumber"}}},
	{"os", "Betriebssystemdetails", [][2]string{{"Version", "Version"}, {"Build", "BuildNumber"}, {"Installation (Rohwert)", "InstallDate"}, {"Letzter Start (Rohwert)", "LastBootUpTime"}, {"Inventar-Systemzeit (Rohwert)", "LocalDateTime"}, {"Systemlaufwerk", "SystemDrive"}}},
	{"mem", "RAM-Modul", [][2]string{{"Steckplatz", "DeviceLocator"}, {"Bank", "BankLabel"}, {"Hersteller", "Manufacturer"}, {"Teilenummer", "PartNumber"}, {"Seriennummer", "SerialNumber"}, {"Nenntakt (MHz)", "Speed"}, {"Konfigurierter Takt (MHz)", "ConfiguredClockSpeed"}}},
	{"disk", "Datenträgerdetails", [][2]string{{"Modell", "Model"}, {"Seriennummer", "SerialNumber"}, {"Firmware", "FirmwareRevision"}, {"Schnittstelle", "InterfaceType"}, {"Medientyp", "MediaType"}, {"Gemeldeter Status", "Status"}}},
	{"network_adapter", "Netzwerkhardware", [][2]string{{"Name", "Name"}, {"Verbindung", "NetConnectionID"}, {"MAC-Adresse", "MACAddress"}, {"Hersteller", "Manufacturer"}}},
}
