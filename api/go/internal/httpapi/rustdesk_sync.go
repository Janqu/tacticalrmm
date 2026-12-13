package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Geräteabgleich mit dem eigenen RustDesk-API-Server (GET /api/integration/devices)
// und Rollout des dort freigegebenen, vorkonfigurierten Clients über den
// bestehenden Skriptweg (runscriptfull).

var (
	rustDeskUUIDPattern    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	rustDeskLinkPattern    = regexp.MustCompile(`^https://[A-Za-z0-9.:/_-]+$`)
	rustDeskReleasePattern = regexp.MustCompile(`^/api/client-updates/[0-9a-f-]{36}/[0-9a-f]{64}/[0-9a-f]{64}/[a-z0-9_-]{1,32}/([0-9a-f]{64})/([A-Za-z0-9._-]{1,128})$`)
	// No redirects: the bearer token must only ever reach the configured host.
	rustDeskHTTPClient = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

type rustDeskDevice struct {
	ID, Hostname, OS, Version string
	Online                    bool
	LastSeen                  *time.Time `json:"last_seen"`
	LastSession               *time.Time `json:"last_session"`
}

type rustDeskRelease struct{ Target, Version, SHA256, Filename, Path string }

type rustDeskInventory struct {
	Devices []rustDeskDevice
	Clients []struct {
		ID, Name string
		Releases []rustDeskRelease
	}
}

func (s *Server) registerRustDeskSync(app *fiber.App) {
	app.Post("/core/rustdesk/sync/", s.authenticate, require("can_edit_core_settings"), s.rustDeskSyncNow)
	app.Get("/rustdesk/devices/", s.authenticate, require("can_list_agents"), s.rustDeskDevices)
	app.Post("/rustdesk/deploy/", s.authenticate, require("can_run_scripts"), s.rustDeskDeploy)
	app.Post("/service_desk/:kind/:pk<regex(^[0-9]+$)>/rustdesk/", s.authenticate, serviceRecordWritePermission, require("can_list_agents"), s.serviceRustDeskStart)
}

func fetchRustDeskInventory(ctx context.Context, cfg rustDeskSettings) (rustDeskInventory, error) {
	var inv rustDeskInventory
	return inv, rustDeskGet(ctx, cfg, "api/integration/devices", nil, &inv)
}

// rustDeskGet reads one integration endpoint of the configured RustDesk server.
func rustDeskGet(ctx context.Context, cfg rustDeskSettings, path string, query url.Values, out any) error {
	base, err := url.Parse(cfg.API)
	if cfg.APIToken == "" || err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil {
		return errors.New("RustDesk-Abgleich ist nicht eingerichtet (API-Adresse und API-Token)")
	}
	target := base.JoinPath(path)
	target.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.APIToken)
	resp, err := rustDeskHTTPClient.Do(req)
	if err != nil {
		return errors.New("RustDesk-Server nicht erreichbar")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("RustDesk-Server antwortet mit Status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return errors.New("Ungültige Antwort des RustDesk-Servers")
	}
	return nil
}

// rustDeskReleases picks the configured client configuration, or the only one
// with published packages.
func rustDeskReleases(inv rustDeskInventory, cfg rustDeskSettings) []rustDeskRelease {
	var found []rustDeskRelease
	n := 0
	for _, client := range inv.Clients {
		if cfg.ClientConfigID != "" && client.ID == cfg.ClientConfigID {
			return client.Releases
		}
		if len(client.Releases) > 0 {
			found, n = client.Releases, n+1
		}
	}
	if cfg.ClientConfigID == "" && n == 1 {
		return found
	}
	return nil
}

func rustDeskReleaseFor(releases []rustDeskRelease, plat, goarch string) (rustDeskRelease, bool) {
	arch := "x86_64"
	if goarch == "arm64" {
		arch = "aarch64"
	}
	var targets []string
	switch plat {
	case "windows":
		targets = []string{"windows-" + arch + "-exe", "windows-" + arch + "-msi", "windows-x86_64-exe", "windows-x86_64-msi"}
	case "linux":
		targets = []string{"linux-" + arch + "-deb"}
	case "darwin":
		targets = []string{"macos-" + arch + "-dmg"}
	}
	for _, target := range targets {
		for _, r := range releases {
			if r.Target == target {
				return r, true
			}
		}
	}
	return rustDeskRelease{}, false
}

func rustDeskVersionParts(v string) ([]int64, bool) {
	var parts []int64
	for _, p := range strings.Split(strings.TrimSpace(v), ".") {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n < 0 {
			return nil, false
		}
		parts = append(parts, n)
	}
	return parts, len(parts) > 0
}

// rustDeskOutdated reports installed < latest; unparsable versions are not flagged.
func rustDeskOutdated(installed, latest string) bool {
	want, ok := rustDeskVersionParts(latest)
	if _, valid := rustDeskVersionParts(installed); !ok || !valid {
		return false
	}
	atLeast, valid := versionAtLeast(installed, want)
	return valid && !atLeast
}

type rustDeskAgentRef struct {
	AgentID, Hostname, ReportedID string
	AbsentSince                   *time.Time // the agent reported that RustDesk is not installed
}
type rustDeskMatch struct{ ID, Source string }

// matchRustDeskDevices links agents to RustDesk IDs: the ID the agent reported
// itself wins; otherwise a hostname that is unique on both sides, unless the agent
// reported RustDesk as not installed and the device was not seen since.
func matchRustDeskDevices(agents []rustDeskAgentRef, devices []rustDeskDevice) map[string]rustDeskMatch {
	out := map[string]rustDeskMatch{}
	claimed := map[string]bool{}
	for _, a := range agents {
		if a.ReportedID != "" {
			out[a.AgentID] = rustDeskMatch{a.ReportedID, "agent"}
			claimed[a.ReportedID] = true
		}
	}
	key := func(h string) string { return strings.ToLower(strings.TrimSpace(h)) }
	deviceHosts, agentHosts := map[string][]rustDeskDevice{}, map[string][]rustDeskAgentRef{}
	for _, d := range devices {
		if !claimed[d.ID] && key(d.Hostname) != "" {
			deviceHosts[key(d.Hostname)] = append(deviceHosts[key(d.Hostname)], d)
		}
	}
	for _, a := range agents {
		if a.ReportedID == "" && key(a.Hostname) != "" {
			agentHosts[key(a.Hostname)] = append(agentHosts[key(a.Hostname)], a)
		}
	}
	for host, refs := range agentHosts {
		if len(refs) != 1 || len(deviceHosts[host]) != 1 {
			continue
		}
		a, d := refs[0], deviceHosts[host][0]
		if a.AbsentSince == nil || d.LastSeen != nil && d.LastSeen.After(*a.AbsentSince) {
			out[a.AgentID] = rustDeskMatch{d.ID, "hostname"}
		}
	}
	return out
}

func (s *Server) rustDeskSyncNow(c fiber.Ctx) error {
	report, err := s.SyncRustDesk(c.Context(), time.Now().UTC(), false)
	if err != nil {
		return fiber.NewError(502, err.Error())
	}
	return c.JSON(report)
}

const (
	rustDeskReportMinVersion  = "2.11.1-qdt21" // older agents do not answer the RPC
	rustDeskReportLimit       = 40
	rustDeskReportConcurrency = 10
	rustDeskReportTimeout     = 15 * time.Second // the agent needs up to 12 seconds
	rustDeskReportBudget      = 20 * time.Second // no new request afterwards
)

// collectRustDeskReports asks recently seen agents for their RustDesk status
// (read-only on the device) and stores the reported IDs. Failures are counted,
// never returned; an unanswered attempt is noted in status.attempted_at and
// retried after two hours, oldest first. "Not installed" is also
// asked again after two hours: a rollout may be under way.
func (s *Server) collectRustDeskReports(ctx context.Context, cfg rustDeskSettings, inventory map[string]rustDeskDevice, now time.Time, stats map[string]any) {
	requested, stored, failed := 0, 0, 0
	defer func() {
		stats["reports_requested"], stats["reports_stored"], stats["reports_failed"] = requested, stored, failed
	}()
	raw, err := cfg.agentJSON()
	if s.NATS == nil || cfg.validate() != nil || err != nil {
		return
	}
	var rows []struct{ AgentID, Version string }
	if err := s.DB.WithContext(ctx).Raw(`SELECT agent_id, version FROM (
 SELECT a.id, a.agent_id, a.version, CASE WHEN d.status->>'installed' IS NOT NULL THEN d.checked_at END AS checked, (d.status->>'attempted_at')::timestamptz AS attempted,
 CASE WHEN d.status->>'installed'='false' THEN CAST(? AS timestamptz) ELSE ? END AS due
 FROM agents_agent a LEFT JOIN qdt_rustdesk_device d ON d.agent_id=a.agent_id
 WHERE a.plat IN ('windows','darwin','linux') AND a.last_seen > ?) c
 WHERE (checked IS NULL OR checked < due) AND (attempted IS NULL OR attempted < ?)
 ORDER BY GREATEST(checked,attempted) NULLS FIRST, id`, now.Add(-2*time.Hour), now.Add(-24*time.Hour), now.Add(-5*time.Minute), now.Add(-2*time.Hour)).Scan(&rows).Error; err != nil {
		stats["reports_error"] = "Statusabfrage nicht möglich"
		return
	}
	var due []string
	for _, row := range rows {
		if _, valid := agentUpdateVersion(row.Version); valid && !agentUpdateOlder(row.Version, rustDeskReportMinVersion) && len(due) < rustDeskReportLimit {
			due = append(due, row.AgentID)
		}
	}
	type answer struct {
		agentID string
		reply   any
		err     error
	}
	jobs, answers := make(chan string, len(due)), make(chan answer)
	for _, id := range due {
		jobs <- id
	}
	close(jobs)
	stop := time.Now().Add(rustDeskReportBudget)
	var workers sync.WaitGroup
	for range min(rustDeskReportConcurrency, len(due)) {
		workers.Go(func() {
			for id := range jobs {
				if ctx.Err() != nil || time.Now().After(stop) {
					return
				}
				reply, err := s.NATS.Request(ctx, id, map[string]any{"func": "rustdesk", "payload": map[string]string{"action": "status", "config": raw}}, rustDeskReportTimeout)
				answers <- answer{id, reply, err}
			}
		})
	}
	go func() { workers.Wait(); close(answers) }()
	// Only this goroutine writes; no transaction is open during the requests.
	for a := range answers {
		requested++
		if a.err == nil {
			var status rustDeskHealth
			if status, a.err = parseRustDeskHealth(a.reply); a.err == nil && status.Busy {
				a.err = errors.New("busy")
			}
			if a.err == nil {
				// Includes an ID held by another agent or not in the inventory.
				a.err = s.storeRustDeskStatus(ctx, a.agentID, status, inventory)
			}
		}
		if a.err == nil {
			stored++
			continue
		}
		failed++
		if errors.Is(a.err, agentbus.ErrUnavailable) {
			continue // broker problem, not the agent's
		}
		if err := s.DB.WithContext(ctx).Exec(`INSERT INTO qdt_rustdesk_device AS d (agent_id,status) SELECT agent_id, jsonb_build_object('attempted_at',CAST(? AS text)) FROM agents_agent WHERE agent_id=?
 ON CONFLICT(agent_id) DO UPDATE SET status=d.status||excluded.status`, now.Format(time.RFC3339), a.agentID).Error; err != nil {
			stats["reports_error"] = "Abfrageversuch konnte nicht gespeichert werden"
		}
	}
}

// SyncRustDesk is the sync-rustdesk scheduled job and the manual "sync now".
func (s *Server) SyncRustDesk(ctx context.Context, now time.Time, dryRun bool) (map[string]any, error) {
	db := s.DB.WithContext(ctx)
	cfg, err := s.loadRustDeskConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.APIToken == "" {
		return map[string]any{"skipped": "not configured"}, nil
	}
	inv, err := fetchRustDeskInventory(ctx, cfg)
	if err != nil {
		return nil, err
	}
	releases := rustDeskReleases(inv, cfg)
	devices := map[string]rustDeskDevice{}
	for _, d := range inv.Devices {
		devices[d.ID] = d
	}
	required := map[[2]int64]bool{}
	for _, id := range cfg.RequiredClients {
		required[[2]int64{0, id}] = true
	}
	for _, id := range cfg.RequiredSites {
		required[[2]int64{1, id}] = true
	}
	stats := map[string]any{"devices": len(inv.Devices), "dry_run": dryRun}
	count := func(key string) { stats[key] = stats[key].(int) + 1 }
	if !dryRun {
		s.collectRustDeskReports(ctx, cfg, devices, now, stats)
	}
	apply := func(tx *gorm.DB) error {
		for _, key := range []string{"missing", "outdated", "alerts_created", "alerts_resolved"} {
			stats[key] = 0
		}
		if !dryRun {
			// An ID reported meanwhile must not be overwritten with an older reading.
			if err := tx.Exec("LOCK TABLE qdt_rustdesk_device IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
				return err
			}
		}
		var agents []struct {
			ID                              int64
			AgentID, Hostname, Plat, Goarch string
			SiteID, ClientID                int64
			MaintenanceMode                 bool
			ReportedID                      string
			AlertID                         *int64
			AbsentSince                     *time.Time
		}
		if err := tx.Raw(`SELECT a.id, a.agent_id, a.hostname, a.plat, COALESCE(a.goarch,'') AS goarch, a.site_id, s.client_id, a.maintenance_mode,
 COALESCE(CASE WHEN d.match_source='hostname' THEN NULLIF(d.status->>'id','') ELSE d.rustdesk_id END,'') AS reported_id, d.alert_id,
 CASE WHEN d.status->>'installed'='false' AND d.status->>'busy'='false' AND d.status->>'error'='' AND COALESCE(d.status->>'last_error','')='' THEN d.checked_at END AS absent_since
 FROM agents_agent a JOIN clients_site s ON s.id=a.site_id LEFT JOIN qdt_rustdesk_device d ON d.agent_id=a.agent_id ORDER BY a.id`).Scan(&agents).Error; err != nil {
			return err
		}
		refs := make([]rustDeskAgentRef, len(agents))
		for i, a := range agents {
			refs[i] = rustDeskAgentRef{a.AgentID, a.Hostname, a.ReportedID, a.AbsentSince}
		}
		matches := matchRustDeskDevices(refs, inv.Devices)
		stats["agents"], stats["matched"] = len(agents), len(matches)
		if !dryRun {
			// Hostname links are recomputed every run; agent-reported IDs stay.
			if err := tx.Exec("UPDATE qdt_rustdesk_device SET rustdesk_id=NULL WHERE match_source='hostname'").Error; err != nil {
				return err
			}
		}
		for _, a := range agents {
			m, linked := matches[a.AgentID]
			dev, known := devices[m.ID]
			latest, _ := rustDeskReleaseFor(releases, a.Plat, a.Goarch)
			state := "ok"
			if !linked || !known {
				state = "missing"
				count("missing")
			} else if rustDeskOutdated(dev.Version, latest.Version) {
				state = "outdated"
				count("outdated")
			}
			alert := (required[[2]int64{0, a.ClientID}] || required[[2]int64{1, a.SiteID}]) && state != "ok" && !a.MaintenanceMode
			if dryRun {
				continue
			}
			var online *bool
			if known {
				online = &dev.Online
			}
			if err := tx.Exec(`INSERT INTO qdt_rustdesk_device(agent_id,rustdesk_id,status,match_source,online,client_version,latest_version,last_seen,last_session,sync_state,synced_at)
 SELECT agent_id, CASE WHEN NOT EXISTS(SELECT 1 FROM qdt_rustdesk_device x WHERE x.rustdesk_id=? AND x.agent_id<>?) THEN NULLIF(?,'') END, '{}'::jsonb, NULLIF(?,''), ?, ?, ?, ?, ?, ?, ? FROM agents_agent WHERE agent_id=?
 ON CONFLICT(agent_id) DO UPDATE SET rustdesk_id=excluded.rustdesk_id, match_source=excluded.match_source, online=excluded.online, client_version=excluded.client_version,
 latest_version=excluded.latest_version, last_seen=excluded.last_seen, last_session=excluded.last_session, sync_state=excluded.sync_state, synced_at=excluded.synced_at`,
				m.ID, a.AgentID, m.ID, m.Source, online, dev.Version, latest.Version, dev.LastSeen, dev.LastSession, state, now, a.AgentID).Error; err != nil {
				return err
			}
			switch {
			case alert && a.AlertID == nil:
				message := fmt.Sprintf("RustDesk · %s\nRustDesk fehlt oder ist nicht beim RustDesk-Server registriert.", a.Hostname)
				if state == "outdated" {
					message = fmt.Sprintf("RustDesk · %s\nRustDesk-Version %s ist veraltet (freigegeben: %s).", a.Hostname, dev.Version, latest.Version)
				}
				row := map[string]any{"agent_id": a.ID, "alert_type": "custom", "severity": "warning", "message": message, "alert_time": now, "hidden": false, "resolved": false, "snoozed": false}
				if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(row).Error; err != nil {
					return err
				}
				id := int64(checkResultInt(row["id"]))
				if err := tx.Exec("UPDATE qdt_rustdesk_device SET alert_id=? WHERE agent_id=?", id, a.AgentID).Error; err != nil {
					return err
				}
				if err := s.enqueueMatrixAlert(tx, id, false); err != nil {
					return err
				}
				if err := s.enqueuePushAlert(tx, id); err != nil {
					return err
				}
				count("alerts_created")
			case !alert && a.AlertID != nil:
				if err := tx.Table("alerts_alert").Where("id=? AND NOT resolved", *a.AlertID).Updates(map[string]any{"resolved": true, "resolved_on": now}).Error; err != nil {
					return err
				}
				if err := tx.Exec("UPDATE qdt_rustdesk_device SET alert_id=NULL WHERE agent_id=?", a.AgentID).Error; err != nil {
					return err
				}
				count("alerts_resolved")
			}
		}
		return nil
	}
	err = db.Transaction(apply)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "40P01" {
		// Deadlock: everything, including queued notifications, was rolled back.
		err = db.Transaction(apply)
	}
	if err == nil && !dryRun {
		err = s.bookRustDeskSessions(ctx, cfg, now, stats)
	}
	return stats, err
}

func (s *Server) rustDeskDevices(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	db := s.DB.WithContext(c.Context())
	q := agentScope(db.Table("qdt_rustdesk_device d").Joins("JOIN agents_agent a ON a.agent_id=d.agent_id").Joins("JOIN clients_site s ON s.id=a.site_id").Joins(remoteConsentJoins), c)
	if id := c.Query("agent_id"); id != "" {
		q = q.Where("a.agent_id = ?", id)
	}
	var rows []struct {
		AgentID       string     `json:"agent_id"`
		RustDeskID    *string    `json:"rustdesk_id" gorm:"column:rustdesk_id"`
		Online        *bool      `json:"online"`
		ClientVersion *string    `json:"client_version"`
		LatestVersion *string    `json:"latest_version"`
		LastSeen      *time.Time `json:"last_seen"`
		LastSession   *time.Time `json:"last_session"`
		SyncState     *string    `json:"sync_state"`
		MatchSource   *string    `json:"match_source"`
		SyncedAt      *time.Time `json:"synced_at"`
		URL           string     `json:"url,omitempty" gorm:"-"`
		// Bei Einwilligungspflicht weder ID noch Link: beides verbindet an der Abfrage vorbei.
		ConsentRequired bool `json:"consent_required"`
	}
	if err := q.Select("d.agent_id, d.rustdesk_id, d.online, d.client_version, d.latest_version, d.last_seen, d.last_session, d.sync_state, d.match_source, d.synced_at, " + remoteConsentMode + "<>'off' AS consent_required").Scan(&rows).Error; err != nil {
		return err
	}
	canConnect := remoteProxyPermissions(principal(c), "vnc")
	for i := range rows {
		// Die ID genügt zum Verbinden: nur mit Fernsteuerungsrecht und ohne Einwilligungspflicht.
		if rows[i].ConsentRequired || !canConnect {
			rows[i].RustDeskID = nil
		}
	}
	if canConnect {
		cfg, err := s.loadRustDeskSettings(c)
		if err != nil {
			return err
		}
		for i := range rows {
			if rows[i].RustDeskID != nil && cfg.Host != "" && cfg.Key != "" {
				rows[i].URL = rustDeskConnectURL(cfg, *rows[i].RustDeskID, "")
			}
		}
	}
	return c.JSON(rows)
}

// rustDeskInstallScript downloads the published package from the configured
// RustDesk server, verifies its SHA-256 and installs it silently. Inputs are
// pattern-checked, so single quotes cannot be broken out of.
func rustDeskInstallScript(plat, link, sha, filename string) (code, shell string) {
	if plat == "windows" {
		install := "$p = Start-Process -FilePath $file -ArgumentList '--silent-install' -Wait -PassThru"
		if strings.HasSuffix(filename, ".msi") {
			install = "$p = Start-Process -FilePath msiexec.exe -ArgumentList '/i', ('\"' + $file + '\"'), '/qn', '/norestart' -Wait -PassThru"
		}
		return `$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$dir = Join-Path $env:TEMP ('qdt-rustdesk-' + [guid]::NewGuid())
New-Item -ItemType Directory -Path $dir | Out-Null
try {
  $file = Join-Path $dir '` + filename + `'
  Invoke-WebRequest -Uri '` + link + `' -OutFile $file -UseBasicParsing
  if ((Get-FileHash -Algorithm SHA256 -Path $file).Hash.ToLower() -ne '` + sha + `') { throw 'SHA-256 des RustDesk-Pakets stimmt nicht' }
  ` + install + `
  if ($p.ExitCode -ne 0 -and $p.ExitCode -ne 3010) { throw ('RustDesk-Installer beendet mit ' + $p.ExitCode) }
  Write-Output 'RustDesk installiert/aktualisiert: ` + filename + `'
} finally {
  Start-Sleep -Seconds 5
  Remove-Item -Recurse -Force -Path $dir -ErrorAction SilentlyContinue
}
`, "powershell"
	}
	return `#!/usr/bin/env bash
set -euo pipefail
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
curl -fsSL --proto '=https' -o "$dir/` + filename + `" '` + link + `'
echo '` + sha + `  '"$dir/` + filename + `" | sha256sum -c -
if command -v apt-get >/dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y "$dir/` + filename + `"
else
  dpkg -i "$dir/` + filename + `"
fi
echo 'RustDesk installiert/aktualisiert: ` + filename + `'
`, "shell"
}

func (s *Server) rustDeskDeploy(c fiber.Ctx) error {
	var body struct {
		Agents []string `json:"agents"`
	}
	if len(c.Body()) > 65536 || json.Unmarshal(c.Body(), &body) != nil || len(body.Agents) == 0 || len(body.Agents) > 1000 {
		return fiber.NewError(400, "Mindestens einen Agent auswählen")
	}
	p := principal(c)
	unique := map[string]bool{}
	for _, id := range body.Agents {
		unique[id] = true
	}
	if p.User.IsInstallerUser || (len(unique) > 1 && !p.Can("can_run_bulk")) {
		return errForbidden()
	}
	ids := make([]string, 0, len(unique))
	for id := range unique {
		ids = append(ids, id)
	}
	db := s.DB.WithContext(c.Context())
	var agents []struct {
		ID                              int64
		AgentID, Hostname, Plat, Goarch string
	}
	if err := agentScope(db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id"), c).Where("a.agent_id IN ?", ids).
		Select("a.id, a.agent_id, a.hostname, a.plat, COALESCE(a.goarch,'') AS goarch").Order("a.id").Scan(&agents).Error; err != nil {
		return err
	}
	if len(agents) != len(ids) {
		return errForbidden()
	}
	cfg, err := s.loadRustDeskSettings(c)
	if err != nil {
		return err
	}
	inv, err := fetchRustDeskInventory(c.Context(), cfg)
	if err != nil {
		return fiber.NewError(502, err.Error())
	}
	releases := rustDeskReleases(inv, cfg)
	type job struct {
		agentID int64
		subject string
		code    string
		shell   string
	}
	var jobs []job
	skipped := []fiber.Map{}
	for _, a := range agents {
		rel, ok := rustDeskReleaseFor(releases, a.Plat, a.Goarch)
		parts := rustDeskReleasePattern.FindStringSubmatch(rel.Path)
		switch {
		case a.Plat == "darwin":
			skipped = append(skipped, fiber.Map{"hostname": a.Hostname, "reason": "macOS: Installation über das RMM nicht unterstützt (DMG und Systemfreigaben)"})
			continue
		case !ok || parts == nil || parts[1] != rel.SHA256 || parts[2] != rel.Filename:
			skipped = append(skipped, fiber.Map{"hostname": a.Hostname, "reason": "Kein freigegebenes RustDesk-Paket für diese Plattform"})
			continue
		}
		link := strings.TrimRight(cfg.API, "/") + rel.Path
		if !rustDeskLinkPattern.MatchString(link) {
			return fiber.NewError(409, "Die RustDesk-API-Adresse enthält Zeichen, die für den Download nicht zulässig sind")
		}
		code, shell := rustDeskInstallScript(a.Plat, link, rel.SHA256, rel.Filename)
		jobs = append(jobs, job{a.ID, a.AgentID, code, shell})
	}
	if len(jobs) == 0 {
		return c.Status(400).JSON(fiber.Map{"detail": "Kein Agent mit passendem RustDesk-Paket", "skipped": skipped})
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent-Kommunikation nicht verfügbar")
	}
	username := p.User.Username
	short := []rune(username)
	if len(short) > 50 {
		short = short[:50]
	}
	var messages []agentbus.Message
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := audit.Write(tx, audit.Entry{Username: username, Action: "rustdesk_deploy", ObjectType: "bulk", Message: fmt.Sprintf("%s requested RustDesk install/update on %d agents", username, len(jobs)), DebugInfo: map[string]any{"ip": clientIP(c)}}); err != nil {
			return err
		}
		for _, j := range jobs {
			var historyID int64
			if err := tx.Raw("INSERT INTO agents_agenthistory (agent_id,time,type,command,username,collector_all_output,save_to_agent_note) VALUES (?, ?, 'script_run', 'RustDesk installieren/aktualisieren', ?, false, false) RETURNING id", j.agentID, time.Now().UTC(), string(short)).Scan(&historyID).Error; err != nil {
				return err
			}
			messages = append(messages, agentbus.Message{Subject: j.subject, Payload: map[string]any{"func": "runscriptfull", "id": historyID, "timeout": 900, "script_args": []string{},
				"payload": map[string]any{"code": j.code, "shell": j.shell}, "run_as_user": false, "env_vars": []string{},
				"nushell_enable_config": s.NushellEnableConfig, "deno_default_permissions": s.DenoDefaultPermissions}})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.NATS.PublishMany(c.Context(), messages, 20*time.Second); err != nil {
		var failure *agentbus.PublishError
		if errors.As(err, &failure) && failure.Ambiguous {
			return c.Status(502).JSON("Der Auftrag wurde möglicherweise gesendet; die Zustellung ist unbestätigt.")
		}
		return c.Status(503).JSON("Auftrag konnte nicht an die Agents gesendet werden.")
	}
	return c.JSON(fiber.Map{"queued": len(jobs), "skipped": skipped})
}
