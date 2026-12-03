package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The notifier runs as a oneshot command. It asks the controllers, compares the answers
// with the open incidents, writes messages into the outbox in the same transaction and
// then sends what is due. Nothing depends on a running API.

type backupNotifyProblem struct {
	Key, Event, Severity, Label, Detail string
	SiteID                              *int64
	Since                               time.Time
}

type backupNotifyDevice struct {
	AgentID  string
	Hostname string
	SiteID   int64
}

// backupNotifySite is what one site's controller answered.
type backupNotifySite struct {
	SiteID  int64
	BaseURL string
	// Each statement holds only together with the ones before it.
	probed   bool // there was time to ask
	reached  bool // the controller answered
	identity bool // the credential was judged
	accepted bool // and is valid
	known    bool // the alerts are complete

	allProfiles, storageKnown bool
	profiles                  []backupControlProfile
	alerts                    []backupControlAlert
	runs                      []backupControlRun
	storage                   []backupControlStorageRow
	free, total               uint64
	client                    *http.Client
	ca                        string
	// Data servers and whether this pass knows their state; complete: all that are in use.
	dataURLs     []string
	dataApproved map[string]bool
	dataProbed   map[string]bool
	dataComplete bool
}

type backupNotifySnapshot struct {
	problems []backupNotifyProblem
	sites    map[int64]*backupNotifySite // enabled connections
	devices  []backupNotifyDevice
	// Checks without a site that gave an answer, by incident key.
	checked map[string]bool
	// Sites (0: none) whose problems could not be stored.
	failed map[int64]error
}

type BackupNotifyOptions struct {
	DiskPath        string
	DiskFreePercent int
	DryRun          bool
	// Sending stops here; the rest stays queued.
	Deadline time.Time
}

type BackupNotifyStats struct {
	Sites    int `json:"sites"`
	Problems int `json:"problems"`
	Queued   int `json:"queued"`
	Sent     int `json:"sent"`
	Unsent   int `json:"unsent"`
}

var errBackupNotifyDry = errors.New("dry run")

// RunBackupNotify performs one complete pass.
func (s *Server) RunBackupNotify(ctx context.Context, now time.Time, opt BackupNotifyOptions) (BackupNotifyStats, error) {
	var stats BackupNotifyStats
	db := s.DB.WithContext(ctx)
	rules, err := backupNotifyLoad(db, "enabled")
	if err != nil {
		return stats, err
	}
	if rules, err = backupNotifyAuthorized(db, rules, func(r backupNotifyRule) {
		if s.Logger != nil {
			s.Logger.Warn("backup notification rule is blocked", "rule_id", r.ID, "reason", r.Blocked)
		}
	}); err != nil {
		return stats, err
	}
	storage := slices.ContainsFunc(rules, func(r backupNotifyRule) bool { _, due := r.digestDue(now); return due })
	snapshot, err := s.backupNotifyGather(ctx, now, opt, storage)
	if err != nil {
		return stats, err
	}
	stats.Sites, stats.Problems = len(snapshot.sites), len(snapshot.problems)
	err = db.Transaction(func(tx *gorm.DB) (err error) {
		if stats.Queued, err = backupNotifyEvaluate(tx, now, snapshot); err == nil && opt.DryRun {
			err = errBackupNotifyDry
		}
		return err
	})
	if s.Logger != nil {
		for site, failed := range snapshot.failed {
			s.Logger.Error("backup problems of a site could not be stored", "site_id", site, "error", failed)
		}
	}
	if errors.Is(err, errBackupNotifyDry) {
		return stats, nil
	}
	if err != nil {
		return stats, err
	}
	for ctx.Err() == nil && (opt.Deadline.IsZero() || time.Now().Before(opt.Deadline)) {
		sent, more, err := backupNotifyDeliver(ctx, s.DB, backupNotifySend)
		if err != nil {
			return stats, err
		}
		if !more {
			break
		}
		if sent {
			stats.Sent++
		} else {
			stats.Unsent++
		}
	}
	return stats, nil
}

func (s *Server) backupNotifyGather(ctx context.Context, now time.Time, opt BackupNotifyOptions, storage bool) (*backupNotifySnapshot, error) {
	out := &backupNotifySnapshot{sites: map[int64]*backupNotifySite{}, checked: map[string]bool{}}
	db := s.DB.WithContext(ctx)
	var rows []backupControlConnection
	if err := db.Table("qdt_backup_control_connection").Where("enabled").Order("site_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	if err := db.Table("agents_agent").Select("agent_id,hostname,site_id").Order("hostname,agent_id").Find(&out.devices).Error; err != nil {
		return nil, err
	}
	allowed, hostnames := map[int64]map[string]bool{}, map[string]string{}
	for _, d := range out.devices {
		if allowed[d.SiteID] == nil {
			allowed[d.SiteID] = map[string]bool{}
		}
		allowed[d.SiteID][d.AgentID] = true
		hostnames[d.AgentID] = d.Hostname
	}
	work, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var wait sync.WaitGroup
	slots := make(chan struct{}, 16)
	for _, row := range rows {
		site := &backupNotifySite{SiteID: row.SiteID, BaseURL: row.BaseURL, ca: row.CAPEM}
		out.sites[row.SiteID] = site
		wait.Add(1)
		go func() {
			defer wait.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			// One slow controller must not use up the time of the others.
			ctx, cancel := context.WithTimeout(work, backupNotifySiteTime)
			defer cancel()
			s.backupNotifyLoadSite(ctx, row, allowed[row.SiteID], site, storage)
		}()
	}
	wait.Wait()
	defer func() {
		for _, site := range out.sites {
			if site.client != nil {
				site.client.CloseIdleConnections()
			}
		}
	}()
	add := func(p backupNotifyProblem) {
		// Texts and times of a controller are only claims.
		if p.Since = p.Since.UTC(); p.Since.Year() < 2000 || p.Since.After(now) {
			p.Since = now
		}
		p.Label, p.Detail = backupNotifyStored(p.Label), backupNotifyStored(p.Detail)
		out.problems = append(out.problems, p)
	}
	for _, row := range rows {
		site, id := out.sites[row.SiteID], row.SiteID
		prefix := fmt.Sprintf("site:%d|", id)
		if site.probed && !site.reached {
			add(backupNotifyProblem{Key: prefix + "controller_unreachable", Event: "controller_unreachable", Severity: "critical", SiteID: &id})
		}
		if site.identity && !site.accepted {
			add(backupNotifyProblem{Key: prefix + "token_failing", Event: "token_failing", Severity: "critical", SiteID: &id})
		}
		for _, a := range site.alerts {
			event, severity := backupNotifyAlert(a.Kind)
			if event == "" {
				continue
			}
			key := prefix + a.Kind + "|" + a.ProfileID
			if a.Kind == "lease_expired" {
				key += "|" + strconv.FormatInt(a.RunID, 10)
			}
			add(backupNotifyProblem{Key: key, Event: event, Severity: severity, SiteID: &id, Label: hostnames[a.AgentID], Detail: a.ProfileName, Since: a.Since})
		}
		for _, r := range site.runs {
			event, severity := backupNotifyRun(r)
			if event == "" || r.FinishedAt == nil || now.Sub(*r.FinishedAt) > 24*time.Hour {
				continue
			}
			add(backupNotifyProblem{Key: fmt.Sprintf("%srun|%d", prefix, r.ID), Event: event, Severity: severity, SiteID: &id, Label: hostnames[r.AgentID], Detail: r.ProfileSnapshot.Name, Since: *r.FinishedAt})
		}
		if !site.allProfiles {
			continue
		}
		planned := map[string]bool{}
		for _, p := range site.profiles {
			planned[p.AgentID] = true
		}
		for _, d := range out.devices {
			if d.SiteID == id && !planned[d.AgentID] {
				add(backupNotifyProblem{Key: prefix + "no_plan|" + d.AgentID, Event: "no_plan", Severity: "info", SiteID: &id, Label: d.Hostname})
			}
		}
	}
	// A plan whose device still lacks its key protects nothing yet.
	var keys []struct {
		SiteID           int64
		AgentID, Profile string
	}
	if err := db.Raw("SELECT m.site_id,m.agent_id,m.profile_id AS profile FROM qdt_backup_control_plan_member m JOIN agents_agent a ON a.agent_id=m.agent_id AND a.site_id=m.site_id WHERE m.profile_id IS NOT NULL AND NOT m.key_ready AND m.last_state='key_required'").Scan(&keys).Error; err != nil {
		return nil, err
	}
	for _, k := range keys {
		id := k.SiteID
		add(backupNotifyProblem{Key: fmt.Sprintf("site:%d|key_missing|%s", id, k.Profile), Event: "key_missing", Severity: "warning", SiteID: &id, Label: hostnames[k.AgentID]})
	}
	backupNotifyInfrastructure(ctx, opt, out, rows, add)
	return out, nil
}

// backupNotifyAlert maps the alerts of a controller to the events of rules.
func backupNotifyAlert(kind string) (event, severity string) {
	switch kind {
	case "backup_failed", "verify_failed", "lease_expired", "no_success":
		return kind, "critical"
	case "backup_overdue", "verify_overdue", "maintenance_long", "local_plan_error", "local_plan_stale":
		return kind, "warning"
	}
	return "", ""
}

// Events that report something finished: told once, never repeated or taken back.
var backupNotifyOnce = []string{"backup_success", "restore_success", "restore_failed"}

func backupNotifyRun(r backupControlRun) (event, severity string) {
	switch {
	case r.Task == nil && (r.Status == "uploaded" || r.Status == "local_complete"):
		return "backup_success", "info"
	case r.Task != nil && r.Status == "restored":
		return "restore_success", "info"
	case r.Task != nil && r.Task.Kind == "restore" && r.Status == "failed":
		return "restore_failed", "critical"
	}
	return "", ""
}

// The controller answers at most this many alerts or profiles.
const backupNotifyListLimit = 100

// What one controller may make a pass do.
const (
	backupNotifyRuns    = 200
	backupNotifyLookups = 20
	backupNotifyOrigins = 8
)

var backupNotifySiteTime, backupNotifyProbeTime = 30 * time.Second, 30 * time.Second

func (s *Server) backupNotifyLoadSite(ctx context.Context, row backupControlConnection, allowed map[string]bool, out *backupNotifySite, storage bool) {
	client, err := s.backupControlClientFor(row)
	if err != nil {
		// A credential that cannot be read needs the same attention as a refused one.
		out.probed, out.reached, out.identity = true, true, true
		return
	}
	out.client = client.client
	if err = client.identity(ctx); err != nil {
		if ctx.Err() != nil {
			return
		}
		var coded *backupControlError
		out.probed = true
		out.reached = errors.As(err, &coded) && (coded.Code == "token_rejected" || coded.Code == "busy")
		out.identity = out.reached && coded.Code == "token_rejected"
		return
	}
	out.probed, out.reached, out.identity, out.accepted = true, true, true, true
	var profiles []backupControlProfile
	var alerts []backupControlAlert
	var runs []backupControlRun
	if client.call(ctx, "GET", "/v1/profiles", "", nil, &profiles) != nil || client.call(ctx, "GET", "/v1/alerts", "", nil, &alerts) != nil || client.call(ctx, "GET", "/v1/runs", "", nil, &runs) != nil {
		return
	}
	out.allProfiles = len(profiles) < backupNotifyListLimit
	out.known = len(alerts) < backupNotifyListLimit
	alerts = alerts[:min(len(alerts), backupNotifyListLimit)]
	for _, r := range runs[:min(len(runs), backupNotifyRuns)] {
		if backupControlRunAllowed(r, allowed) {
			out.runs = append(out.runs, r)
		}
	}
	own := map[string]backupControlProfile{}
	for _, p := range profiles {
		own[p.ID] = p
		if allowed[p.AgentID] {
			out.profiles = append(out.profiles, p)
		}
	}
	lookups := 0
	for _, a := range alerts {
		p, ok := own[a.ProfileID]
		if !ok && !out.allProfiles && backupControlUUID.MatchString(a.ProfileID) {
			if lookups++; lookups > backupNotifyLookups || client.call(ctx, "GET", "/v1/profiles/"+a.ProfileID, "", nil, &p) != nil {
				out.known = false
				continue
			}
			own[a.ProfileID] = p
		}
		// A device that is no longer at this site may belong to another customer now.
		if allowed[p.AgentID] {
			a.ProfileName, a.AgentID = p.Name, p.AgentID
			out.alerts = append(out.alerts, a)
		}
	}
	if storage {
		var rows []backupControlStorageRow
		if out.storageKnown = client.call(ctx, "GET", "/v1/storage", "", nil, &rows) == nil; out.storageKnown {
			for _, r := range rows {
				if allowed[r.AgentID] {
					out.storage = append(out.storage, r)
				}
			}
		}
	}
	var health struct {
		Storage *struct {
			Free  uint64 `json:"free_bytes"`
			Total uint64 `json:"total_bytes"`
		} `json:"storage"`
		DataURL string `json:"data_url"`
	}
	urls := []string{}
	err = client.call(ctx, "GET", "/v1/health", "", nil, &health)
	out.dataComplete = out.allProfiles && (err == nil || backupPlanStatus(err) == 404) // older controllers lack it
	if err == nil {
		if health.Storage != nil {
			out.free, out.total = health.Storage.Free, health.Storage.Total
		}
		urls = append(urls, health.DataURL)
	}
	for _, p := range out.profiles {
		urls = append(urls, p.DataURL)
	}
	for _, raw := range urls {
		if origin, err := backupControlOrigin(raw); raw != "" && err == nil && !slices.Contains(out.dataURLs, origin) {
			if len(out.dataURLs) == backupNotifyOrigins {
				out.dataComplete = false
				break
			}
			out.dataURLs = append(out.dataURLs, origin)
		}
	}
	approved, err := backupControlDataOrigins(s.DB.WithContext(ctx), row)
	if err != nil {
		out.dataURLs, out.dataComplete = nil, false
		return
	}
	out.dataApproved = map[string]bool{}
	for _, origin := range out.dataURLs {
		out.dataApproved[origin] = slices.Contains(approved, origin) || backupNotifyHost(origin) == backupNotifyHost(row.BaseURL)
	}
}

// backupNotifyInfrastructure checks what serves several customers: disks and data servers.
func backupNotifyInfrastructure(ctx context.Context, opt BackupNotifyOptions, out *backupNotifySnapshot, rows []backupControlConnection, add func(backupNotifyProblem)) {
	low := func(key, event, label string, free int) {
		out.checked[key] = true
		if free >= opt.DiskFreePercent {
			return
		}
		severity := "warning"
		if free < opt.DiskFreePercent/2 {
			severity = "critical"
		}
		add(backupNotifyProblem{Key: key, Event: event, Severity: severity, Label: label, Detail: fmt.Sprintf("noch %d %% frei", free)})
	}
	if opt.DiskPath != "" {
		if used := diskUsagePercent(opt.DiskPath); used >= 0 {
			low("rmm_disk_low", "rmm_disk_low", "RMM-Server", 100-used)
		}
	}
	probes := backupNotifyProbeAll(ctx, out, rows)
	for _, row := range rows {
		site, id := out.sites[row.SiteID], row.SiteID
		if key := "storage_low|" + site.BaseURL; site.total > 0 && !out.checked[key] {
			low(key, "storage_low", strings.TrimPrefix(site.BaseURL, "https://"), int(site.free*100/site.total))
		}
		site.dataProbed = map[string]bool{}
		for _, origin := range site.dataURLs {
			state := probes[backupNotifyProbe{site.ca, origin, site.dataApproved[origin]}]
			site.dataProbed[origin] = state != ""
			// A problem of every site that uses it, so that client rules see theirs.
			if state == "down" {
				add(backupNotifyProblem{Key: backupNotifyDataKey(id, origin), Event: "data_unreachable", Severity: "critical", SiteID: &id, Detail: strings.TrimPrefix(origin, "https://")})
			}
		}
	}
}

func backupNotifyDataKey(site int64, origin string) string {
	return fmt.Sprintf("site:%d|data_unreachable|%s", site, origin)
}

func backupNotifyHost(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// backupNotifyProbe: the same address may be trusted at one site and not at another.
type backupNotifyProbe struct {
	ca, origin string
	approved   bool
}

// backupNotifyProbeAll asks every data server once, in a time of its own. A missing
// answer means that there was no time for it.
func backupNotifyProbeAll(ctx context.Context, out *backupNotifySnapshot, rows []backupControlConnection) map[backupNotifyProbe]string {
	ctx, cancel := context.WithTimeout(ctx, backupNotifyProbeTime)
	defer cancel()
	states := map[backupNotifyProbe]string{}
	seen := map[backupNotifyProbe]bool{}
	var mu sync.Mutex
	var wait sync.WaitGroup
	slots := make(chan struct{}, 16)
	// The first address of every site comes before the second of any.
	for n := range backupNotifyOrigins {
		for _, row := range rows {
			site := out.sites[row.SiteID]
			if n >= len(site.dataURLs) || site.client == nil {
				continue
			}
			probe := backupNotifyProbe{site.ca, site.dataURLs[n], site.dataApproved[site.dataURLs[n]]}
			if seen[probe] {
				continue
			}
			seen[probe] = true
			wait.Add(1)
			go func() {
				defer wait.Done()
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-slots }()
				state := backupNotifyReady(ctx, site.client, probe)
				mu.Lock()
				defer mu.Unlock()
				states[probe] = state
			}()
		}
	}
	wait.Wait()
	return states
}

var errBackupNotifyPrivate = errors.New("address is not public")

// backupNotifyReady answers up, down, private or nothing. Addresses a controller merely
// names may not lead into the network of the RMM.
func backupNotifyReady(parent context.Context, client *http.Client, probe backupNotifyProbe) string {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe.origin+"/readyz", nil)
	if err != nil {
		return "down"
	}
	limited := *client
	if transport, ok := client.Transport.(*http.Transport); ok {
		transport = transport.Clone()
		transport.DisableKeepAlives = true
		if !probe.approved {
			transport.DialContext = (&net.Dialer{Control: func(network, address string, conn syscall.RawConn) error {
				if urlActionDialControl(network, address, conn) != nil {
					return errBackupNotifyPrivate
				}
				return nil
			}}).DialContext
		}
		limited.Transport = transport
	} else if !probe.approved {
		return "private"
	}
	res, err := limited.Do(req)
	switch {
	case errors.Is(err, errBackupNotifyPrivate):
		return "private"
	case parent.Err() != nil:
		return ""
	case err != nil:
		return "down"
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return "down"
	}
	return "up"
}

// covered reports whether this pass could have seen the incident; only then does its
// absence mean that it ended. Keys are stored as hashes.
func (p *backupNotifySnapshot) covered(key, event string, site *int64) bool {
	id := int64(0)
	if site != nil {
		id = *site
	}
	if p.failed[id] != nil {
		return false
	}
	if site == nil {
		for checked := range p.checked {
			if backupHash(checked) == key {
				return true
			}
		}
		used := event != "storage_low"
		for _, s := range p.sites {
			used = used || backupHash("storage_low|"+s.BaseURL) == key
		}
		return !used
	}
	s := p.sites[*site]
	if s == nil { // no longer connected
		return true
	}
	switch event {
	case "controller_unreachable":
		return s.probed
	case "token_failing":
		return s.identity
	case "data_unreachable":
		for _, origin := range s.dataURLs {
			if backupHash(backupNotifyDataKey(*site, origin)) == key {
				return s.dataProbed[origin]
			}
		}
		return s.dataComplete // no longer in use
	case "no_plan":
		return s.allProfiles
	case "key_missing":
		return true
	}
	return s.known
}

// How long a problem must last before anybody is told; a restart is none.
var backupNotifyDelay = map[string]time.Duration{"controller_unreachable": 15 * time.Minute, "data_unreachable": 15 * time.Minute, "token_failing": 15 * time.Minute}

const backupNotifyWeek = 7 * 24 * time.Hour

func (r backupNotifyRule) location() *time.Location {
	name := "Europe/Berlin"
	if r.Quiet != nil {
		name = r.Quiet.Timezone
	}
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	return time.UTC
}

// quiet compares wall clock times, so clock changes need no special care.
func (r backupNotifyRule) quiet(now time.Time) bool {
	q := r.Quiet
	if q == nil {
		return false
	}
	clock := now.In(r.location()).Format("15:04")
	if q.From < q.To {
		return clock >= q.From && clock < q.To
	}
	return clock >= q.From || clock < q.To
}

// digestDue names the latest occurrence of the report by its local date. One missed for
// a day is skipped; one from before the rule existed never was due.
func (r backupNotifyRule) digestDue(now time.Time) (string, bool) {
	if r.Digest != "daily" && r.Digest != "weekly" {
		return "", false
	}
	clock, err := time.Parse("15:04", r.DigestTime)
	if err != nil {
		return "", false
	}
	local := now.In(r.location())
	for back := 0; back <= 1; back++ {
		at := time.Date(local.Year(), local.Month(), local.Day()-back, clock.Hour(), clock.Minute(), 0, 0, r.location())
		if at.After(now) || now.Sub(at) >= 24*time.Hour || at.Before(r.CreatedAt) {
			continue
		}
		if r.Digest == "weekly" && (int(at.Weekday())+6)%7+1 != r.DigestWeekday {
			continue
		}
		return at.Format("2006-01-02"), true
	}
	return "", false
}

type backupNotifyIncident struct {
	ID         int64
	Key        string
	Event      string
	Severity   string
	SiteID     *int64
	ClientID   *int64
	Site       string
	Client     string
	Label      string
	Detail     string
	Since      time.Time
	OpenedAt   time.Time
	ResolvedAt *time.Time
}

// inScope: incidents of no site concern global rules only.
func (r backupNotifyRule) inScope(i backupNotifyIncident) bool {
	same := func(a, b *int64) bool { return a != nil && b != nil && *a == *b }
	return r.Scope == "global" || r.Scope == "client" && same(r.ClientID, i.ClientID) || r.Scope == "site" && same(r.SiteID, i.SiteID)
}

func (r backupNotifyRule) matches(i backupNotifyIncident) bool {
	return r.inScope(i) && slices.Contains(r.Events, i.Event) && slices.Index(backupNotifySeverities, i.Severity) >= slices.Index(backupNotifySeverities, r.MinSeverity)
}

type backupNotifyNotice struct {
	IncidentID int64
	Recipient  string
	RuleID     int64
	OutboxID   int64
	SentAt     time.Time
	Resolved   bool
}

type backupNotifyMessage struct {
	ID, RuleID                                    int64
	Scope, Kind, Recipient, Subject, Body, Dedupe string
	ClientID, SiteID                              *int64
	TransactionID                                 string
	Event, Severity, Client, Site, Host           string
	Attempts, Ambiguous                           int
	CreatedAt                                     time.Time
}

func (r backupNotifyRule) message(kind, recipient, subject, body string) backupNotifyMessage {
	return backupNotifyMessage{RuleID: r.ID, Scope: r.Scope, ClientID: r.ClientID, SiteID: r.SiteID, Kind: kind, Recipient: recipient, Subject: subject, Body: body}
}

// describe summarizes the incidents of a message for the history.
func (m backupNotifyMessage) describe(list []backupNotifyIncident) backupNotifyMessage {
	worst := -1
	for _, i := range list {
		if rank := slices.Index(backupNotifySeverities, i.Severity); rank > worst {
			worst, m.Event, m.Severity = rank, i.Event, i.Severity
		}
	}
	common := func(value func(backupNotifyIncident) string, several string) string {
		first := value(list[0])
		for _, i := range list {
			if value(i) != first {
				return several
			}
		}
		return backupNotifyText(first)
	}
	m.Client = common(func(i backupNotifyIncident) string { return i.Client }, "mehrere")
	m.Site = common(func(i backupNotifyIncident) string { return i.Site }, "mehrere")
	m.Host = common(func(i backupNotifyIncident) string { return i.Label }, fmt.Sprintf("%d Einträge", len(list)))
	return m
}

// backupNotifyQueue returns 0 for a message that was queued before.
func backupNotifyQueue(tx *gorm.DB, m backupNotifyMessage, now time.Time) (int64, error) {
	var dedupe any
	if m.Dedupe != "" {
		dedupe = m.Dedupe
	}
	var ids []int64
	err := tx.Raw(`INSERT INTO qdt_backup_notify_outbox(rule_id,scope,client_id,site_id,kind,recipient,dedupe,event,severity,client,site,host,subject,body,transaction_id,created_at,next_attempt_at) VALUES(?,?,?,?,?,?,?,?,COALESCE(NULLIF(?,''),'info'),?,?,?,?,?,?::uuid,?,?) ON CONFLICT(dedupe) DO NOTHING RETURNING id`,
		m.RuleID, m.Scope, m.ClientID, m.SiteID, m.Kind, m.Recipient, dedupe, m.Event, m.Severity, m.Client, m.Site, m.Host, m.Subject, m.Body, uuid.NewString(), now, now).Scan(&ids).Error
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	return ids[0], nil
}

type backupNotifyTold struct {
	incident  int64
	recipient string
}

// backupNotifyEvaluate brings incidents and outbox up to date in one transaction: a
// crash either changed nothing or happened after everything was stored.
func backupNotifyEvaluate(tx *gorm.DB, now time.Time, snapshot *backupNotifySnapshot) (int, error) {
	now = now.UTC()
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('qdt_backup_notify'))").Error; err != nil {
		return 0, err
	}
	incidents, err := backupNotifyIncidents(tx, now, snapshot)
	if err != nil {
		return 0, err
	}
	rules, err := backupNotifyLoad(tx, "enabled")
	if err != nil {
		return 0, err
	}
	if rules, err = backupNotifyAuthorized(tx, rules, nil); err != nil {
		return 0, err
	}
	// The broadest rule speaks first; a recipient hears of an incident once.
	order := []string{"global", "client", "site"}
	slices.SortStableFunc(rules, func(a, b backupNotifyRule) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.Scope), slices.Index(order, b.Scope)), cmp.Compare(a.ID, b.ID))
	})
	var stored []backupNotifyNotice
	if err = tx.Table("qdt_backup_notify_notice").Where("NOT resolved").Find(&stored).Error; err != nil {
		return 0, err
	}
	notices := map[backupNotifyTold]backupNotifyNotice{}
	for _, n := range stored {
		notices[backupNotifyTold{n.IncidentID, n.Recipient}] = n
	}
	queued, err := backupNotifyOpen(tx, now, rules, incidents, notices)
	if err != nil {
		return queued, err
	}
	n, err := backupNotifyEnded(tx, now, rules, incidents, notices)
	if queued += n; err != nil {
		return queued, err
	}
	for _, r := range rules {
		date, due := r.digestDue(now)
		if !due {
			continue
		}
		subject, body, err := backupNotifyDigest(tx, r, now, snapshot, incidents)
		if err != nil {
			return queued, err
		}
		for _, recipient := range r.recipients() {
			m := r.message("digest", recipient, subject, body)
			m.Dedupe = fmt.Sprintf("digest:%d:%s:%s", r.ID, date, recipient)
			id, err := backupNotifyQueue(tx, m, now)
			if err != nil {
				return queued, err
			}
			if id > 0 {
				queued++
			}
		}
	}
	for _, query := range []string{
		"DELETE FROM qdt_backup_notify_incident WHERE resolved_at<?::timestamptz-interval '30 days'",
		"DELETE FROM qdt_backup_notify_outbox WHERE created_at<?::timestamptz-interval '90 days'",
	} {
		if err = tx.Exec(query, now).Error; err != nil {
			return queued, err
		}
	}
	return queued, nil
}

// backupNotifyIncidents stores the problems of this pass and ends the ones that are gone.
func backupNotifyIncidents(tx *gorm.DB, now time.Time, snapshot *backupNotifySnapshot) ([]backupNotifyIncident, error) {
	// Keys from before the hashes; one that stays the same is not a new problem.
	if err := tx.Exec(`UPDATE qdt_backup_notify_incident i SET key=encode(sha256(convert_to(key,'UTF8')),'hex') WHERE key !~ '^[0-9a-f]{64}$'
		AND NOT (resolved_at IS NULL AND EXISTS(SELECT 1 FROM qdt_backup_notify_incident h WHERE h.resolved_at IS NULL AND h.key=encode(sha256(convert_to(i.key,'UTF8')),'hex')))`).Error; err != nil {
		return nil, err
	}
	seen, bySite, order := map[string]bool{}, map[int64][]backupNotifyProblem{}, []int64{}
	for _, p := range snapshot.problems {
		id := int64(0)
		if p.SiteID != nil {
			id = *p.SiteID
		}
		if bySite[id] == nil {
			order = append(order, id)
		}
		bySite[id] = append(bySite[id], p)
	}
	for _, id := range order {
		// What cannot be stored for one site must not end the pass for the others.
		err := tx.Transaction(func(tx *gorm.DB) error {
			for _, p := range bySite[id] {
				key := backupHash(p.Key)
				seen[key] = true
				if err := tx.Exec(`INSERT INTO qdt_backup_notify_incident(key,event,severity,site_id,label,detail,since,opened_at) VALUES(?,?,?,?,?,?,?,?)
					ON CONFLICT(key) WHERE resolved_at IS NULL DO UPDATE SET severity=excluded.severity,label=excluded.label,detail=excluded.detail`, key, p.Event, p.Severity, p.SiteID, p.Label, p.Detail, p.Since, now).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			if snapshot.failed == nil {
				snapshot.failed = map[int64]error{}
			}
			snapshot.failed[id] = err
		}
	}
	var incidents []backupNotifyIncident
	if err := tx.Raw(`SELECT i.*,COALESCE(x.name,'') AS site,x.client_id,COALESCE(c.name,'') AS client FROM qdt_backup_notify_incident i LEFT JOIN clients_site x ON x.id=i.site_id LEFT JOIN clients_client c ON c.id=x.client_id
		WHERE i.resolved_at IS NULL OR EXISTS(SELECT 1 FROM qdt_backup_notify_notice n WHERE n.incident_id=i.id AND NOT n.resolved) ORDER BY c.name,x.name,i.label,i.id`).Scan(&incidents).Error; err != nil {
		return nil, err
	}
	for n := range incidents {
		i := &incidents[n]
		if i.ResolvedAt == nil && !seen[i.Key] && snapshot.covered(i.Key, i.Event, i.SiteID) {
			if err := tx.Exec("UPDATE qdt_backup_notify_incident SET resolved_at=? WHERE id=?", now, i.ID).Error; err != nil {
				return nil, err
			}
			i.ResolvedAt = &now
		}
	}
	return incidents, nil
}

// backupNotifyOpen queues one message per rule and recipient with everything new to them.
func backupNotifyOpen(tx *gorm.DB, now time.Time, rules []backupNotifyRule, incidents []backupNotifyIncident, notices map[backupNotifyTold]backupNotifyNotice) (int, error) {
	// Missing plans are collected for a week per recipient.
	var latest []struct {
		Recipient string
		SentAt    time.Time
	}
	if err := tx.Raw(`SELECT n.recipient,max(n.sent_at) AS sent_at FROM qdt_backup_notify_notice n JOIN qdt_backup_notify_incident i ON i.id=n.incident_id WHERE i.event='no_plan' GROUP BY n.recipient`).Scan(&latest).Error; err != nil {
		return 0, err
	}
	weekly := map[string]time.Time{}
	for _, l := range latest {
		weekly[l.Recipient] = l.SentAt
	}
	queued := 0
	for _, r := range rules {
		if r.quiet(now) {
			continue
		}
		for _, recipient := range r.recipients() {
			var list []backupNotifyIncident
			fresh, plansDue := false, now.Sub(weekly[recipient]) >= backupNotifyWeek
			for _, i := range incidents {
				if i.ResolvedAt != nil || !r.matches(i) || now.Sub(i.OpenedAt) < backupNotifyDelay[i.Event] {
					continue
				}
				n, known := notices[backupNotifyTold{i.ID, recipient}]
				once := slices.Contains(backupNotifyOnce, i.Event)
				switch {
				case once && (known || i.Since.Before(r.CreatedAt)):
					continue
				case i.Event == "no_plan" && !plansDue: // no rule owns an incident and silences others
					continue
				case !known:
					fresh = true
				case i.Event != "no_plan" && (r.RepeatHours == 0 || now.Sub(n.SentAt) < time.Duration(r.RepeatHours)*time.Hour):
					continue
				}
				list = append(list, i)
			}
			if len(list) == 0 {
				continue
			}
			kind, title := "reminder", "Erinnerung"
			if fresh {
				kind, title = "open", "Meldung"
			}
			subject, body := backupNotifyRender(r, title, list)
			id, err := backupNotifyQueue(tx, r.message(kind, recipient, subject, body).describe(list), now)
			if err != nil {
				return queued, err
			}
			queued++
			for _, i := range list {
				if err = tx.Exec(`INSERT INTO qdt_backup_notify_notice(incident_id,recipient,rule_id,outbox_id,sent_at) VALUES(?,?,?,?,?)
					ON CONFLICT(incident_id,recipient) DO UPDATE SET rule_id=excluded.rule_id,outbox_id=excluded.outbox_id,sent_at=excluded.sent_at`, i.ID, recipient, r.ID, id, now).Error; err != nil {
					return queued, err
				}
				notices[backupNotifyTold{i.ID, recipient}] = backupNotifyNotice{IncidentID: i.ID, Recipient: recipient, RuleID: r.ID, OutboxID: id, SentAt: now}
				if i.Event == "no_plan" {
					weekly[recipient] = now
				}
			}
		}
	}
	return queued, nil
}

// backupNotifyEnded tells everybody who was told of the beginning and still may know.
func backupNotifyEnded(tx *gorm.DB, now time.Time, rules []backupNotifyRule, incidents []backupNotifyIncident, notices map[backupNotifyTold]backupNotifyNotice) (int, error) {
	byRule := map[int64]backupNotifyRule{}
	for _, r := range rules {
		byRule[r.ID] = r
	}
	type group struct {
		rule      int64
		recipient string
	}
	ended := map[group][]backupNotifyIncident{}
	// In the order of the incidents, which are sorted by customer and site.
	for _, i := range incidents {
		if i.ResolvedAt == nil {
			continue
		}
		for key, n := range notices {
			if key.incident != i.ID {
				continue
			}
			tell := func(r backupNotifyRule) bool { return slices.Contains(r.recipients(), key.recipient) && r.inScope(i) }
			if i.Event != "no_plan" && !slices.Contains(backupNotifyOnce, i.Event) && slices.ContainsFunc(rules, tell) {
				// Preferably by the rule that told of the beginning, else by any that may.
				awake := func(r backupNotifyRule) bool { return tell(r) && !r.quiet(now) }
				at := slices.IndexFunc(rules, func(r backupNotifyRule) bool { return r.ID == n.RuleID && awake(r) })
				if at < 0 {
					at = slices.IndexFunc(rules, awake)
				}
				if at < 0 {
					continue
				}
				g := group{rules[at].ID, key.recipient}
				ended[g] = append(ended[g], i)
			}
			if err := tx.Exec("UPDATE qdt_backup_notify_notice SET resolved=true WHERE incident_id=? AND recipient=?", key.incident, key.recipient).Error; err != nil {
				return 0, err
			}
		}
	}
	queued := 0
	for g, list := range ended {
		subject, body := backupNotifyRender(byRule[g.rule], "Entwarnung", list)
		if _, err := backupNotifyQueue(tx, byRule[g.rule].message("resolved", g.recipient, subject, body).describe(list), now); err != nil {
			return queued, err
		}
		queued++
	}
	return queued, nil
}

const backupNotifyLines = 100

func backupNotifyPlace(i backupNotifyIncident) string {
	if i.SiteID == nil {
		return "Sicherungssystem"
	}
	return backupNotifyText(i.Client) + " / " + backupNotifyText(i.Site)
}

// backupNotifyList groups the lines of one site under its name.
func backupNotifyList(r backupNotifyRule, list []backupNotifyIncident) (text string, places []string) {
	var out strings.Builder
	last := ""
	for n, i := range list {
		place := backupNotifyPlace(i)
		if !slices.Contains(places, place) {
			places = append(places, place)
		}
		if n >= backupNotifyLines {
			continue
		}
		if place != last {
			out.WriteString("\n" + place + "\n")
			last = place
		}
		line := "- " + backupNotifyEvents[i.Event]
		if i.Label != "" {
			line += ": " + backupNotifyText(i.Label)
		}
		if i.Detail != "" {
			line += " (" + backupNotifyText(i.Detail) + ")"
		}
		out.WriteString(line + ", seit " + i.Since.In(r.location()).Format("02.01.2006 15:04") + "\n")
	}
	if more := len(list) - backupNotifyLines; more > 0 {
		fmt.Fprintf(&out, "\n… und %d weitere\n", more)
	}
	return out.String(), places
}

func backupNotifyRender(r backupNotifyRule, title string, list []backupNotifyIncident) (subject, body string) {
	text, places := backupNotifyList(r, list)
	place := fmt.Sprintf("%d Standorte", len(places))
	if len(places) == 1 {
		place = places[0]
	}
	what := fmt.Sprintf("%d Einträge", len(list))
	if len(list) == 1 {
		what = backupNotifyEvents[list[0].Event]
	}
	runes := []rune("QDT Backup: " + title + ", " + what + " – " + place)
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes), title + "\n" + text
}

// backupNotifyDigest reports the scope of one rule.
func backupNotifyDigest(tx *gorm.DB, r backupNotifyRule, now time.Time, snapshot *backupNotifySnapshot, incidents []backupNotifyIncident) (subject, body string, err error) {
	q := tx.Table("clients_site x").Select("x.id,x.name AS site,c.name AS client").Joins("JOIN clients_client c ON c.id=x.client_id").Order("c.name,x.name,x.id")
	switch r.Scope {
	case "client":
		q = q.Where("x.client_id=?", r.ClientID)
	case "site":
		q = q.Where("x.id=?", r.SiteID)
	}
	var sites []struct {
		ID           int64
		Site, Client string
	}
	if err = q.Find(&sites).Error; err != nil {
		return
	}
	place := "alle Kunden"
	if len(sites) > 0 && r.Scope == "client" {
		place = backupNotifyText(sites[0].Client)
	}
	if len(sites) > 0 && r.Scope == "site" {
		place = backupNotifyText(sites[0].Client) + " / " + backupNotifyText(sites[0].Site)
	}
	var protected, unknown int
	var source, stored int64
	var unprotected []string
	var oldest time.Time
	oldestName := ""
	for _, site := range sites {
		state := snapshot.sites[site.ID]
		newest := map[string]time.Time{}
		if state != nil {
			for _, row := range state.storage {
				source += row.BytesSource
				stored += row.BytesUploadedTotal
				if row.Points > 0 && row.Newest != nil && row.Newest.After(newest[row.AgentID]) {
					newest[row.AgentID] = *row.Newest
				}
			}
		}
		for _, d := range snapshot.devices {
			if d.SiteID != site.ID {
				continue
			}
			name := backupNotifyText(site.Client) + " / " + backupNotifyText(site.Site) + ": " + backupNotifyText(d.Hostname)
			at, ok := newest[d.AgentID]
			switch {
			case state != nil && !state.storageKnown:
				unknown++
			case ok:
				protected++
				if oldest.IsZero() || at.Before(oldest) {
					oldest, oldestName = at, name
				}
			default:
				unprotected = append(unprotected, name)
			}
		}
	}
	period := "Tagesbericht"
	if r.Digest == "weekly" {
		period = "Wochenbericht"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s für %s, %s\n\nGeschützte Geräte: %d\nUngeschützte Geräte: %d\n", period, place, now.In(r.location()).Format("02.01.2006 15:04"), protected, len(unprotected))
	if unknown > 0 {
		fmt.Fprintf(&out, "Nicht prüfbar (Controller nicht erreichbar oder zu alt): %d\n", unknown)
	}
	fmt.Fprintf(&out, "Gesicherte Datenmenge: %s\nBelegt im Online-Speicher: %s\n", backupNotifySize(source), backupNotifySize(stored))
	if !oldest.IsZero() {
		fmt.Fprintf(&out, "Älteste letzte Sicherung: %s (%s)\n", oldest.In(r.location()).Format("02.01.2006 15:04"), oldestName)
	}
	var open []backupNotifyIncident
	for _, i := range incidents {
		if i.ResolvedAt == nil && r.inScope(i) && i.Severity != "info" && now.Sub(i.OpenedAt) >= backupNotifyDelay[i.Event] {
			open = append(open, i)
		}
	}
	list, _ := backupNotifyList(r, open)
	fmt.Fprintf(&out, "Offene Störungen: %d\n%s", len(open), list)
	if len(unprotected) > 0 {
		out.WriteString("\nOhne Sicherung:\n")
		for n, name := range unprotected {
			if n == backupNotifyLines {
				fmt.Fprintf(&out, "… und %d weitere\n", len(unprotected)-n)
				break
			}
			out.WriteString("- " + name + "\n")
		}
	}
	return "QDT Backup: " + period + " – " + place, out.String(), nil
}

func backupNotifySize(n int64) string {
	value, unit := float64(n), 0
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	for value >= 1000 && unit < len(units)-1 {
		value, unit = value/1000, unit+1
	}
	return strings.Replace(strconv.FormatFloat(value, 'f', min(unit, 1), 64), ".", ",", 1) + " " + units[unit]
}
