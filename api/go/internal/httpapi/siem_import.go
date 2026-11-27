package httpapi

import (
	"context"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	siemConcurrency = 8
	siemLimit       = 128
	siemMaxSequence = int64(1<<53 - 1)
)

var siemStreamID = regexp.MustCompile("^[A-Za-z0-9_-]{1,80}$")
var siemLabel = regexp.MustCompile("^[a-z][a-z0-9_-]{0,63}$")
var errSIEMLease = errors.New("SIEM import lease or agent enrollment changed")

const siemEnrolledAgent = `EXISTS (
 SELECT 1 FROM accounts_user u JOIN authtoken_token t ON t.user_id=u.id
 WHERE u.agent_id=a.id AND u.username=a.agent_id
 AND u.is_active AND NOT u.is_superuser AND NOT u.is_staff AND NOT u.is_installer_user
 AND length(t.key)>0
)`

type siemAgent struct {
	ID      int64
	SiteID  int64
	AgentID string
}

type siemCursor struct {
	SiteID           int64
	StreamID         string
	Sequence         int64
	DroppedThrough   int64
	DroppedPending   int64
	PendingWatermark int64
	LostEvents       int64
	Resets           int64
	RebasePending    bool
}

func (s *Server) RunSIEMImport(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.pollSIEMAgents(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil && s.Logger != nil {
			s.Logger.Error("SIEM agent polling failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) pollSIEMAgents(ctx context.Context, now time.Time) error {
	var agents []siemAgent
	query := s.DB.WithContext(ctx).Table("agents_agent a").
		Select("a.id, a.site_id, a.agent_id").
		Joins("LEFT JOIN go_siem_cursor p ON p.agent_id=a.id").
		Where("a.last_seen>=? AND (p.agent_id IS NULL OR p.next_poll_at<=?)", now.Add(-15*time.Minute), now).
		Where(siemEnrolledAgent).
		Order("p.next_poll_at NULLS FIRST, a.id").Limit(siemConcurrency)
	if err := query.Scan(&agents).Error; err != nil {
		return err
	}

	var wg sync.WaitGroup
	for _, agent := range agents {
		wg.Go(func() { s.pollSIEMAgent(ctx, agent, now) })
	}
	wg.Wait()
	return nil
}

func (s *Server) pollSIEMAgent(parent context.Context, agent siemAgent, now time.Time) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	token := uuid.NewString()
	var cursor siemCursor
	claim := s.DB.WithContext(ctx).Raw(`
 INSERT INTO go_siem_cursor (agent_id,site_id,next_poll_at,poll_token)
 SELECT a.id,a.site_id,?,? FROM agents_agent a WHERE a.id=? AND a.agent_id=? AND a.site_id=? AND `+siemEnrolledAgent+`
 ON CONFLICT (agent_id) DO UPDATE SET next_poll_at=EXCLUDED.next_poll_at,poll_token=EXCLUDED.poll_token
 WHERE go_siem_cursor.next_poll_at<=?
 RETURNING site_id,stream_id,sequence,dropped_through,dropped_pending,pending_watermark,lost_events,resets,rebase_pending`,
		now.Add(2*time.Minute), token, agent.ID, agent.AgentID, agent.SiteID, now).Scan(&cursor)
	if claim.Error != nil || claim.RowsAffected != 1 {
		if claim.Error != nil && parent.Err() == nil && s.Logger != nil {
			s.Logger.Error("SIEM import claim failed", "error", claim.Error)
		}
		return
	}

	retry := time.Minute
	for range 4 {
		batch, err := s.NATS.ReadSIEM(ctx, agent.AgentID, cursor.StreamID, cursor.Sequence)
		if err != nil {
			retry = 5 * time.Minute
			break
		}
		if batch.ExportDisabled && batch.AgentID == agent.AgentID {
			break
		}
		next, alerts, err := normalizeSIEMPage(agent, cursor, batch)
		if err != nil {
			retry = 5 * time.Minute
			if s.Logger != nil {
				s.Logger.Warn("invalid SIEM page rejected", "agent_id", agent.ID)
			}
			break
		}
		err = s.commitSIEMPage(ctx, agent, token, next, alerts, time.Now().UTC())
		if err != nil {
			if !errors.Is(err, errSIEMLease) && parent.Err() == nil && s.Logger != nil {
				s.Logger.Error("SIEM page persistence failed", "error", err)
			}
			break
		}
		cursor = next
		if !batch.More {
			retry = time.Minute
			break
		}
		retry = 5 * time.Second
	}

	finishCtx, finish := context.WithTimeout(parent, 5*time.Second)
	defer finish()
	if err := s.DB.WithContext(finishCtx).Table("go_siem_cursor").
		Where("agent_id=? AND poll_token=?", agent.ID, token).
		Update("next_poll_at", time.Now().UTC().Add(retry)).Error; err != nil && parent.Err() == nil && s.Logger != nil {
		s.Logger.Error("SIEM poll scheduling failed", "error", err)
	}
}

func (s *Server) commitSIEMPage(ctx context.Context, agent siemAgent, token string, next siemCursor, alerts []map[string]any, now time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		authorized := tx.Raw("SELECT a.id FROM agents_agent a WHERE a.id=? AND a.agent_id=? AND a.site_id=? AND "+siemEnrolledAgent+" FOR SHARE OF a",
			agent.ID, agent.AgentID, agent.SiteID).Scan(new(int64))
		if authorized.Error != nil {
			return authorized.Error
		}
		if authorized.RowsAffected != 1 {
			return errSIEMLease
		}

		cursor := tx.Table("go_siem_cursor").Where("agent_id=? AND poll_token=? AND next_poll_at>?", agent.ID, token, now).
			Updates(map[string]any{
				"site_id": next.SiteID, "stream_id": next.StreamID, "sequence": next.Sequence,
				"dropped_through": next.DroppedThrough, "dropped_pending": next.DroppedPending,
				"pending_watermark": next.PendingWatermark,
				"lost_events":       next.LostEvents, "resets": next.Resets, "checked_at": now, "rebase_pending": next.RebasePending,
			})
		if cursor.Error != nil {
			return cursor.Error
		}
		if cursor.RowsAffected != 1 {
			return errSIEMLease
		}
		if len(alerts) == 0 {
			return nil
		}
		return tx.Table("go_siem_alert").Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "agent_id"}, {Name: "stream_id"}, {Name: "sequence"}},
			DoNothing: true,
		}).Create(&alerts).Error
	})
}

func normalizeSIEMPage(agent siemAgent, cursor siemCursor, batch agentbus.SIEMBatch) (siemCursor, []map[string]any, error) {
	if batch.AgentID != agent.AgentID || !siemStreamID.MatchString(batch.StreamID) ||
		batch.DroppedThrough < 0 || batch.DroppedPending < 0 || batch.DroppedPending > siemMaxSequence ||
		batch.NextAfter < 0 || batch.NextAfter > siemMaxSequence || len(batch.Events) > siemLimit {
		return cursor, nil, agentbus.ErrInvalidReply
	}
	streamChanged := cursor.StreamID != "" && batch.StreamID != cursor.StreamID
	if (streamChanged && !batch.Reset) || (cursor.StreamID == "" && batch.Reset) {
		return cursor, nil, agentbus.ErrInvalidReply
	}
	base := cursor.Sequence
	if batch.Reset {
		base = 0
	}
	base = max(base, batch.DroppedThrough)
	if batch.NextAfter < base || batch.NextAfter-base != int64(len(batch.Events)) || (batch.More && len(batch.Events) == 0) {
		return cursor, nil, agentbus.ErrInvalidReply
	}

	next := cursor
	next.SiteID, next.StreamID, next.Sequence = agent.SiteID, batch.StreamID, batch.NextAfter
	if batch.Reset && !streamChanged && batch.NextAfter >= cursor.Sequence {
		return cursor, nil, agentbus.ErrInvalidReply
	}
	siteChanged := cursor.SiteID != agent.SiteID
	rebase := siteChanged || cursor.RebasePending
	if rebase {
		// Never show a previous tenant's yet-unread on-device backlog after a site transfer.
		next.DroppedThrough, next.DroppedPending, next.LostEvents, next.Resets = batch.DroppedThrough, 0, 0, 0
		next.PendingWatermark = batch.DroppedPending
		next.RebasePending = batch.More
	} else {
		seen, pending := max(cursor.Sequence, cursor.DroppedThrough), cursor.PendingWatermark
		if batch.Reset {
			next.Resets = min(siemMaxSequence, next.Resets+1)
		}
		if streamChanged {
			seen, pending = 0, 0
		}
		newPending := max(0, batch.DroppedPending-pending)
		next.LostEvents = min(siemMaxSequence, next.LostEvents+max(0, batch.DroppedThrough-seen)+newPending)
		next.DroppedThrough = batch.DroppedThrough
		next.DroppedPending = min(siemMaxSequence, next.DroppedPending+newPending)
		next.PendingWatermark = max(pending, batch.DroppedPending)
		if batch.Reset && !streamChanged {
			next.DroppedThrough = max(next.DroppedThrough, cursor.DroppedThrough)
		}
	}

	alerts := make([]map[string]any, 0)
	for i, event := range batch.Events {
		if event.Sequence != base+int64(i)+1 {
			return cursor, nil, agentbus.ErrInvalidReply
		}
		if event.Kind != "ids_finding" || rebase {
			continue
		}
		row, err := normalizeSIEMAlert(agent, batch.StreamID, event)
		if err != nil {
			return cursor, nil, err
		}
		alerts = append(alerts, row)
	}
	return next, alerts, nil
}

func normalizeSIEMAlert(agent siemAgent, stream string, event agentbus.SIEMEvent) (map[string]any, error) {
	f := event.Finding
	if f == nil || event.Time.Year() < 1970 || event.Time.Year() > 9999 ||
		!siemLabel.MatchString(event.Source) || !siemLabel.MatchString(f.Vector) || !siemSeverity(f.Severity) ||
		event.EventID < 0 || event.EventID > 65535 || f.SourcePort < 0 || f.SourcePort > 65535 ||
		f.DestinationPort < 0 || f.DestinationPort > 65535 {
		return nil, agentbus.ErrInvalidReply
	}
	if (f.Direction != "" && f.Direction != "inbound" && f.Direction != "outbound") ||
		(f.Stage != "" && !siemLabel.MatchString(f.Stage)) || (f.Protocol != "" && !siemLabel.MatchString(f.Protocol)) {
		return nil, agentbus.ErrInvalidReply
	}
	src, sourceOK := siemIP(event.SourceIP, f.SourceIP)
	dest, destOK := siemIP(event.DestinationIP, f.DestinationIP)
	if !sourceOK || !destOK {
		return nil, agentbus.ErrInvalidReply
	}
	return map[string]any{
		"agent_id": agent.ID, "site_id": agent.SiteID, "stream_id": stream, "sequence": event.Sequence,
		"time": event.Time.UTC(), "source": event.Source, "kind": event.Kind, "vector": f.Vector,
		"severity": f.Severity, "stage": f.Stage, "direction": f.Direction, "source_ip": src,
		"source_port": f.SourcePort, "destination_ip": dest, "destination_port": f.DestinationPort,
		"protocol": f.Protocol, "process": siemDisplay(f.Process, 255),
		"detail": siemDisplay(f.Detail, 1000), "event_id": event.EventID,
	}, nil
}

func siemSeverity(value string) bool {
	return value == "low" || value == "medium" || value == "high"
}

func siemIP(outer, inner string) (string, bool) {
	if outer == "" {
		outer = inner
	}
	if outer == "" {
		return "", true
	}
	address, err := netip.ParseAddr(outer)
	if err != nil {
		return "", false
	}
	normalized := address.WithZone("").Unmap()
	if inner != "" {
		second, err := netip.ParseAddr(inner)
		if err != nil || second.WithZone("").Unmap() != normalized {
			return "", false
		}
	}
	return normalized.String(), true
}

func siemDisplay(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, value)
	if len(value) <= limit {
		return value
	}
	for !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit]
}
