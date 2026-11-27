package httpapi

import (
	"context"
	"os"
	"strconv"
	"time"
)

type mcpApprovalPushSend func(context.Context, string, string, string, map[string]string) error

func (s *Server) RunMCPFlowApprovalPushes(ctx context.Context) {
	owner, err := strconv.ParseInt(os.Getenv("QDT_MCP_PHONE_USER_ID"), 10, 64)
	if err != nil || owner < 1 || os.Getenv("QDT_MCP_PHONE_URL") == "" || s.Login.Redis == nil {
		return
	}
	var sendFCM, sendAPNS mcpApprovalPushSend
	if s.PushDeliveriesEnabled && s.PushSender != nil {
		sendFCM = s.PushSender.SendData
	}
	if apns, err := newAPNSSender(); err == nil && apns != nil {
		sendAPNS = apns.send
	} else if err != nil && s.Logger != nil {
		s.Logger.Warn("MCP flow APNs configuration invalid")
	}
	if sendFCM == nil && sendAPNS == nil {
		return
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.notifyDueMCPFlows(ctx, owner, sendFCM, sendAPNS); err != nil && ctx.Err() == nil && s.Logger != nil {
			s.Logger.Warn("MCP flow approval notification failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) notifyDueMCPFlows(ctx context.Context, owner int64, sendFCM, sendAPNS mcpApprovalPushSend) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	db := s.DB.WithContext(ctx)
	var due []struct {
		ID        int64
		ExpiresAt time.Time
	}
	var pending int64
	err := db.Model(&mcpFlowApproval{}).Where("owner_id=? AND decision IS NULL AND due_at<=now() AND expires_at>now()", owner).Limit(1).Count(&pending).Error
	if err != nil || pending == 0 {
		return err
	}
	p, err := s.mcpOAuthPrincipal(ctx, db, owner)
	if err != nil {
		return err
	}
	if !mcpCanScheduleFlow(p) {
		return nil
	}
	gate := &mcpPhoneGate{owner: owner, server: s, requireSignatures: mcpPhoneSignaturesRequired()}
	prefix := gate.prefix()
	pairing := []string{prefix + "device"}
	if gate.requireSignatures {
		pairing = append(pairing, prefix+"public-key")
	}
	paired, err := s.Login.Redis.Exists(ctx, pairing...).Result()
	if err != nil || paired != int64(len(pairing)) {
		return err
	}
	err = db.Raw(`
		SELECT a.id, a.expires_at
		FROM go_mcp_flow_approval a
		JOIN qdt_mcp_oauth_grants g ON g.id=a.grant_id AND g.user_id=a.owner_id
		JOIN go_automation_flow f ON f.id=a.flow_id AND f.version=a.version AND f.enabled
		WHERE a.owner_id=? AND a.decision IS NULL AND a.due_at<=now() AND a.expires_at>now()
			AND g.approved AND NOT g.revoked AND g.expires_at>now() AND a.agent_id IN (?)
		ORDER BY a.due_at, a.id LIMIT 16`, owner, flowScopedAgents(db, p)).Scan(&due).Error
	if err != nil || len(due) == 0 {
		return err
	}
	var tokens []string
	send := sendFCM
	if sendAPNS != nil {
		if token := gate.pairedAPNSToken(ctx); token != "" {
			tokens, send = []string{token}, sendAPNS
		}
	}
	if len(tokens) == 0 && sendFCM != nil {
		if err := db.Table("agents_pushtoken").Where("user_id=?", owner).Pluck("token", &tokens).Error; err != nil {
			return err
		}
	}
	if len(tokens) == 0 {
		return nil
	}
	var deliveryErr error
	for _, request := range due {
		ttl := time.Until(request.ExpiresAt)
		if ttl <= 0 {
			continue
		}
		// shortcut: best-effort notification; never replay a provider timeout that might already have delivered.
		claimed, err := s.Login.Redis.SetNX(ctx, prefix+"flow-push:"+strconv.FormatInt(request.ID, 10), "1", ttl).Result()
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		for _, token := range tokens {
			if err := send(ctx, token, "RMM-Freigabe fällig", "Öffne die App, um die geplante Prüfung zu prüfen und zu entscheiden.",
				map[string]string{"type": "mcp_flow_approval"}); err != nil {
				deliveryErr = err
			}
		}
	}
	return deliveryErr
}
