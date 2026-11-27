package httpapi

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/redis/go-redis/v9"
)

func TestMCPFlowDuePushPostgres(t *testing.T) {
	db := healthReportTestDB(t)
	addr := os.Getenv("QDT_SECURITY_TEST_REDIS")
	if addr == "" {
		t.Skip("set QDT_SECURITY_TEST_REDIS to a disposable local Redis address")
	}
	owner := time.Now().UnixNano()
	t.Setenv("QDT_MCP_PHONE_USER_ID", strconv.FormatInt(owner, 10))
	t.Setenv("QDT_MCP_PHONE_URL", "https://web.example/mcp/approvals")
	t.Setenv("QDT_MCP_WRITE_USER_IDS", "")
	t.Setenv("QDT_MCP_PHONE_REQUIRE_SIGNATURES", "")
	t.Setenv("QDT_MCP_PHONE_ENROLLMENT_SHA256", "")
	exec := func(query string, values ...any) {
		t.Helper()
		if err := db.Exec(query, values...).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AutoMigrate(&accounts.User{}, &mcpFlowApproval{}, &mcpOAuthGrant{}); err != nil {
		t.Fatal(err)
	}
	exec("CREATE TABLE go_automation_flow (id bigint PRIMARY KEY, version int, enabled bool)")
	exec("CREATE TABLE agents_pushtoken (user_id bigint, token text)")
	exec("INSERT INTO go_automation_flow VALUES (1,1,true)")
	exec("INSERT INTO agents_pushtoken VALUES (?,'paired-owner-token'),(?,'other-account-token')", owner, owner+1)
	user := accounts.User{ID: owner, Username: "test-push-owner", IsActive: true, IsSuperuser: true}
	grant := mcpOAuthGrant{ID: "push-test-grant", UserID: &owner, Approved: true, ExpiresAt: time.Now().Add(time.Hour)}
	revoked := grant
	revoked.ID, revoked.Revoked = "push-test-revoked-grant", true
	for _, row := range []any{&user, &grant, &revoked} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	var agentID string
	if err := db.Table("agents_agent").Select("agent_id").Order("id").Limit(1).Scan(&agentID).Error; err != nil || agentID == "" {
		t.Fatalf("test agent missing: %v", err)
	}
	s := securityServer(db)
	s.Login.Redis = redis.NewClient(&redis.Options{Addr: addr})
	prefix := (&mcpPhoneGate{owner: owner}).prefix()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.Login.Redis.Del(ctx, prefix+"device", prefix+"apns-token", prefix+"flow-push:1", prefix+"flow-push:5").Err()
		_ = s.Login.Redis.Close()
	})
	if err := s.Login.Redis.Set(t.Context(), prefix+"device", "paired", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	denied := "denied"
	for _, row := range []mcpFlowApproval{
		{ID: 1, FlowID: 1, Version: 1, OwnerID: owner, GrantID: grant.ID, AgentID: agentID, DueAt: now.Add(time.Minute), ExpiresAt: now.Add(15 * time.Minute)},
		{ID: 2, FlowID: 1, Version: 1, OwnerID: owner, GrantID: grant.ID, AgentID: agentID, DueAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute)},
		{ID: 3, FlowID: 1, Version: 1, OwnerID: owner, GrantID: revoked.ID, AgentID: agentID, DueAt: now.Add(-time.Minute), ExpiresAt: now.Add(15 * time.Minute)},
		{ID: 4, FlowID: 1, Version: 1, OwnerID: owner, GrantID: grant.ID, AgentID: agentID, DueAt: now.Add(-time.Minute), ExpiresAt: now.Add(15 * time.Minute), Decision: &denied},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	deliveries := 0
	send := func(_ context.Context, token, title, body string, data map[string]string) error {
		deliveries++
		if token != "paired-owner-token" || title == "" || body == "" || len(data) != 1 || data["type"] != "mcp_flow_approval" {
			return fmt.Errorf("unexpected push routing or payload")
		}
		return nil
	}
	if err := s.notifyDueMCPFlows(t.Context(), owner, send, nil); err != nil || deliveries != 0 {
		t.Fatalf("before due: deliveries=%d, err=%v", deliveries, err)
	}
	exec("UPDATE go_mcp_flow_approval SET due_at=now()-interval '1 minute' WHERE id=1")
	for range 2 {
		if err := s.notifyDueMCPFlows(t.Context(), owner, send, nil); err != nil {
			t.Fatal(err)
		}
	}
	if deliveries != 1 {
		t.Fatalf("deliveries=%d, want 1", deliveries)
	}
	const apnsToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if err := s.Login.Redis.Set(t.Context(), prefix+"apns-token", "paired:"+apnsToken, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	row := mcpFlowApproval{ID: 5, FlowID: 1, Version: 1, OwnerID: owner, GrantID: grant.ID, AgentID: agentID,
		DueAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute)}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	apnsDeliveries := 0
	if err := s.notifyDueMCPFlows(t.Context(), owner, send, func(_ context.Context, token, _, _ string, _ map[string]string) error {
		if token != apnsToken {
			return fmt.Errorf("unexpected APNs recipient")
		}
		apnsDeliveries++
		return nil
	}); err != nil || apnsDeliveries != 1 || deliveries != 1 {
		t.Fatalf("scheduled APNs=%d, FCM=%d, err=%v", apnsDeliveries, deliveries, err)
	}
}
