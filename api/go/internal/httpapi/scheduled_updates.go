package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/pep440"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Distinct session locks: one runner per job; the jobs may overlap each other.
const (
	winUpdateInstallLock int64 = 0x54524d4d57494e49
	agentAutoUpdateLock  int64 = 0x54524d4d41555444
)

// JobPublisher is the bounded fire-and-forget NATS publish used by one-shot jobs.
type JobPublisher interface {
	Publish(ctx context.Context, subject string, payload map[string]any, timeout time.Duration) error
}

type PublishJobStats struct {
	Job            string `json:"job"`
	Selected       int    `json:"selected"`
	Eligible       int    `json:"eligible"`
	Due            int    `json:"due"`
	Published      int    `json:"published"`
	Skipped        int    `json:"skipped"`
	Failed         int    `json:"failed"`
	Uncertain      int    `json:"uncertain"`
	DryRun         bool   `json:"dry_run"`
	Disabled       bool   `json:"disabled"`
	AlreadyRunning bool   `json:"already_running"`
}

type scheduledAgent struct {
	ID              int64
	AgentID         string
	Hostname        string
	Version         string
	Plat            string
	OperatingSystem string
	GoArch          *string `gorm:"column:goarch"`
	LastSeen        *time.Time
	OfflineTime     int64
	OverdueTime     int64
}

var errDryRunRollback = errors.New("dry run rollback")

// withJobLock pins one connection so the session advisory lock is released on
// the same backend that acquired it.
func withJobLock(ctx context.Context, db *gorm.DB, key int64, busy *bool, fn func(conn *gorm.DB) error) error {
	return db.WithContext(ctx).Connection(func(pinned *gorm.DB) error {
		// NewDB: chained queries must not share one mutable statement.
		conn := pinned.Session(&gorm.Session{NewDB: true})
		var acquired bool
		if err := conn.Raw("SELECT pg_try_advisory_lock(?)", key).Scan(&acquired).Error; err != nil {
			return err
		}
		if !acquired {
			*busy = true
			return nil
		}
		defer conn.WithContext(context.Background()).Exec("SELECT pg_advisory_unlock(?)", key)
		return fn(conn)
	})
}

// publishPaced sends one message and pauses after every 40th, mirroring the
// Celery bulk-task pacing. Any error aborts the job; an ambiguous send is never retried.
func publishPaced(ctx context.Context, bus JobPublisher, stats *PublishJobStats, pause time.Duration, agentID string, payload map[string]any) error {
	if err := bus.Publish(ctx, agentID, payload, 10*time.Second); err != nil {
		var failure *agentbus.PublishError
		if errors.As(err, &failure) && failure.Ambiguous {
			stats.Uncertain++
			return fmt.Errorf("ambiguous publish for agent %s", agentID)
		}
		stats.Failed++
		return fmt.Errorf("publish for agent %s", agentID)
	}
	stats.Published++
	if stats.Published%40 == 0 && pause > 0 {
		timer := time.NewTimer(pause)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

// scheduledAgentColumns are the scheduledAgent fields; without an explicit
// Select gorm reads every column, including the agent inventory.
const scheduledAgentColumns = "id,agent_id,hostname,version,plat,operating_system,goarch,last_seen,offline_time,overdue_time"

func scheduledAgents(conn *gorm.DB, where string, args ...any) ([]scheduledAgent, error) {
	var agents []scheduledAgent
	query := conn.Table("agents_agent").Select(scheduledAgentColumns).Order("id")
	if where != "" {
		query = query.Where(where, args...)
	}
	return agents, query.Find(&agents).Error
}

func writeDebugLog(tx *gorm.DB, levels []string, agentPK int64, level, logType, message string, now time.Time) error {
	return tx.Exec(`INSERT INTO logs_debuglog (entry_time,agent_id,log_level,log_type,message)
 SELECT ?,?,?,?,? WHERE (SELECT agent_debug_level FROM core_coresettings ORDER BY id LIMIT 1) IN ?`,
		now, agentPK, level, logType, message, levels).Error
}

// winUpdateDue mirrors check_agent_update_schedule_task, including its month
// clamp: day>28 becomes 28 in February and 30 in March/June/September/November
// (not April), so day 31 never runs in April and day 29 runs on 30 March.
func winUpdateDue(policy map[string]any, local time.Time) bool {
	if policy["run_time_hour"] == nil || checkResultInt(policy["run_time_hour"]) != local.Hour() {
		return false
	}
	switch policy["run_time_frequency"] {
	case "daily":
		weekday := (int(local.Weekday()) + 6) % 7 // Python Monday=0
		for _, day := range checkResultArray(policy["run_time_days"]) {
			if day != nil && checkResultInt(day) == weekday {
				return true
			}
		}
	case "monthly":
		if policy["run_time_day"] == nil {
			return false
		}
		day := checkResultInt(policy["run_time_day"])
		if day > 28 {
			switch local.Month() {
			case time.February:
				day = 28
			case time.March, time.June, time.September, time.November:
				day = 30
			}
		}
		return local.Day() == day
	}
	return false
}

// InstallScheduledWinUpdates replaces winupdate.tasks.check_agent_update_schedule_task.
// Each due agent is claimed (patches_last_installed, debug log) and committed before
// installwinupdates is published. A crash after the claim skips this window rather
// than risking a second install; a definite publish failure releases the claim.
func (s *Server) InstallScheduledWinUpdates(ctx context.Context, bus JobPublisher, now time.Time, dryRun, disabled bool, pause time.Duration) (PublishJobStats, error) {
	stats := PublishJobStats{Job: "install-scheduled-win-updates", DryRun: dryRun, Disabled: disabled}
	if disabled {
		return stats, nil
	}
	if bus == nil && !dryRun {
		return stats, errors.New("agent messaging is not configured")
	}
	now = now.UTC()
	minimum, _ := pep440.Parse("1.3.0")
	err := withJobLock(ctx, s.DB, winUpdateInstallLock, &stats.AlreadyRunning, func(conn *gorm.DB) error {
		agents, err := scheduledAgents(conn, "")
		if err != nil {
			return err
		}
		stats.Selected = len(agents)
		var targets []scheduledAgent
		for _, agent := range agents {
			version, err := pep440.Parse(agent.Version)
			if err != nil {
				stats.Skipped++
				continue
			}
			row := agentListRow{LastSeen: agent.LastSeen, OfflineTime: agent.OfflineTime, OverdueTime: agent.OverdueTime}
			if pep440.Compare(version, minimum) >= 0 && agentStatus(&row, now) == "online" && agent.Plat != "linux" && agent.Plat != "darwin" {
				targets = append(targets, agent)
			}
		}
		stats.Eligible = len(targets)
		var defaultZone string
		if err := conn.Raw("SELECT default_time_zone FROM core_coresettings ORDER BY id LIMIT 1").Scan(&defaultZone).Error; err != nil {
			return err
		}
		for _, agent := range targets {
			if err := ctx.Err(); err != nil {
				return err
			}
			var guids []*string
			var previous *time.Time
			due := false
			evaluate := func(tx *gorm.DB) error {
				var locked struct {
					Plat                 string
					TimeZone             *string
					PatchesLastInstalled *time.Time
				}
				if err := tx.Raw("SELECT plat,time_zone,patches_last_installed FROM agents_agent WHERE id=? FOR UPDATE", agent.ID).Scan(&locked).Error; err != nil {
					return err
				}
				if locked.Plat == "linux" || locked.Plat == "darwin" {
					return nil
				}
				if err := pruneSupersededUpdates(tx, agent.ID); err != nil {
					return err
				}
				var err error
				if guids, err = approvedUpdateGUIDs(tx, agent.ID); err != nil || len(guids) == 0 {
					return err
				}
				policy, err := effectiveWinUpdatePolicy(tx, agent.AgentID, nil)
				if err != nil {
					return err
				}
				zone := defaultZone
				if locked.TimeZone != nil && *locked.TimeZone != "" {
					zone = *locked.TimeZone
				}
				// Source aborts the whole task on an invalid zone; skip only this agent.
				location, err := time.LoadLocation(zone)
				if err != nil || zone == "" {
					stats.Skipped++
					return nil
				}
				local := now.In(location)
				if last := locked.PatchesLastInstalled; last != nil && last.In(location).Format("2006-01-02") == local.Format("2006-01-02") {
					return nil
				}
				if !winUpdateDue(policy, local) {
					return nil
				}
				due, previous = true, locked.PatchesLastInstalled
				if err := tx.Exec("UPDATE agents_agent SET patches_last_installed=? WHERE id=?", now, agent.ID).Error; err != nil {
					return err
				}
				return writeDebugLog(tx, []string{"info"}, agent.ID, "info", "win_updates", "Installing windows updates on "+agent.Hostname, now)
			}
			err := conn.Transaction(func(tx *gorm.DB) error {
				if err := evaluate(tx); err != nil || !dryRun {
					return err
				}
				return errDryRunRollback // prune, policy creation and claim are all discarded
			})
			if err != nil && !errors.Is(err, errDryRunRollback) {
				return fmt.Errorf("evaluate windows updates for agent %s: %w", agent.AgentID, err)
			}
			if !due {
				continue
			}
			stats.Due++
			if dryRun {
				continue
			}
			err = publishPaced(ctx, bus, &stats, pause, agent.AgentID, map[string]any{"func": "installwinupdates", "guids": installGUIDPayload(guids)})
			if err != nil {
				if stats.Failed > 0 {
					// Not sent: release only our own claim so a rerun in the window can install.
					conn.WithContext(context.Background()).Exec("UPDATE agents_agent SET patches_last_installed=? WHERE id=? AND patches_last_installed=?", previous, agent.ID, now)
				}
				return err
			}
		}
		return nil
	})
	return stats, err
}

// AutoUpdateAgents replaces agents.tasks.auto_self_agent_update_task
// (update_agents + send_agent_update_task with force=False). An existing pending
// action is retained; new claims commit before agentupdate is published. Artifact naming and
// URLs follow the Go /agents/update/ route (QDT artifacts), not the upstream
// code-signing/GitHub URL.
func (s *Server) AutoUpdateAgents(ctx context.Context, bus JobPublisher, now time.Time, latest, artifactBase string, dryRun, disabled bool, pause time.Duration) (PublishJobStats, error) {
	if client, ok := bus.(*agentbus.Client); ok {
		bus = acknowledgedAgentUpdate{client}
	}
	return s.autoUpdateAgents(ctx, bus, now, latest, artifactBase, dryRun, disabled, pause, loadAgentUpdateManifest)
}

func (s *Server) autoUpdateAgents(ctx context.Context, bus JobPublisher, now time.Time, latest, artifactBase string, dryRun, disabled bool, pause time.Duration, manifest func(context.Context, string, string) (map[string]string, error)) (PublishJobStats, error) {
	stats := PublishJobStats{Job: "agent-auto-update", DryRun: dryRun, Disabled: disabled}
	if disabled {
		return stats, nil
	}
	now = now.UTC()
	if _, valid := agentUpdateVersion(latest); !valid {
		return stats, errors.New("invalid configured latest agent version")
	}
	base, err := installerURL(artifactBase)
	if err != nil || !strings.HasPrefix(base, "https://") {
		return stats, errors.New("AGENT_ARTIFACT_BASE_URL must use HTTPS")
	}
	if bus == nil && !dryRun {
		return stats, errors.New("agent messaging is not configured")
	}
	var enabled []bool
	if err := s.DB.WithContext(ctx).Raw("SELECT agent_auto_update FROM core_coresettings ORDER BY id LIMIT 1").Scan(&enabled).Error; err != nil {
		return stats, err
	}
	if len(enabled) == 0 || !enabled[0] {
		stats.Disabled = true
		return stats, nil
	}
	// Match manual updates, including read-only manifest verification in previews.
	hashes, err := manifest(ctx, base, latest)
	if err != nil {
		return stats, errors.New("published agent checksums could not be verified")
	}
	err = withJobLock(ctx, s.DB, agentAutoUpdateLock, &stats.AlreadyRunning, func(conn *gorm.DB) error {
		agents, err := scheduledAgents(conn, "version <> ?", latest)
		if err != nil {
			return err
		}
		stats.Selected = len(agents)
		for _, agent := range agents {
			if err := ctx.Err(); err != nil {
				return err
			}
			var details map[string]any
			claimed := false
			if err := conn.Transaction(func(tx *gorm.DB) error {
				blocked, err := rolloutBlocksUpdates(tx)
				if err != nil {
					return err
				}
				if blocked {
					stats.Skipped++
					return nil
				}
				// Share the agent row lock with manual updates and recheck live metadata.
				var current scheduledAgent
				if err := tx.Table("agents_agent").Select(scheduledAgentColumns).Where("id=?", agent.ID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&current).Error; err != nil {
					return err
				}
				if !agentUpdateOlder(current.Version, latest) {
					return nil
				}
				stats.Eligible++
				if !agentUpdateOSCompatible(current.Plat, current.OperatingSystem) {
					stats.Skipped++
					return nil
				}
				status := agentStatus(&agentListRow{LastSeen: current.LastSeen, OfflineTime: current.OfflineTime, OverdueTime: current.OverdueTime}, now)
				if status != "online" || !agentUpdateOlder("1.3.0", current.Version) {
					stats.Skipped++
					return nil
				}
				if current.GoArch == nil || *current.GoArch == "" {
					stats.Skipped++
					if dryRun {
						return nil
					}
					return writeDebugLog(tx, []string{"info", "warning"}, current.ID, "info", "agent_issues", "Unable to determine arch. Skipping agent update.", now)
				}
				name, err := qdtAgentArtifactName(latest, current.Plat, *current.GoArch)
				if err != nil {
					stats.Skipped++
					return nil
				}
				pendingID, due, err := pendingAgentUpdateDue(tx, current.ID, now)
				if err != nil {
					return err
				}
				if !due {
					stats.Skipped++
					return nil
				}
				name, err = publishedAgentArtifact(hashes, latest, current.Plat, *current.GoArch, false)
				if err != nil {
					return errors.New("published agent package has no verified checksum")
				}
				details = map[string]any{"url": base + "/" + name, "version": latest, "inno": name, "sha256": hashes[name], "signature": agentUpdateSignature(hashes, name)}
				stats.Due++
				if dryRun {
					return nil
				}
				encoded, err := json.Marshal(details)
				if err != nil {
					return err
				}
				claimed, err = claimAgentUpdate(tx, current.ID, pendingID, encoded, now)
				if err != nil {
					return err
				}
				agent.AgentID = current.AgentID
				return nil
			}); err != nil {
				return err
			}
			if !claimed {
				continue
			}
			if err := publishPaced(ctx, bus, &stats, pause, agent.AgentID, map[string]any{"func": "agentupdate", "payload": details}); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
			}
		}
		return nil
	})
	return stats, err
}
