package httpapi

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestAgentSecurityPolicyLegacyVersionPostgres(t *testing.T) {
	db := healthReportTestDB(t)
	if err := db.Exec("ALTER TABLE agents_agent ADD COLUMN version text DEFAULT '2.11.1-qdt20'").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE agents_agent SET agent_id = agent_id || '-policy-fixture'").Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: db}
	app := fiber.New()
	app.Get("/agents/:agent_id/security-policy/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{Role: &accounts.Role{ID: 7, CanListAgents: true, CanListAlerts: true}})
		return s.agentSecurityPolicy(c)
	})
	for _, check := range []struct {
		id, version string
		status      int
	}{
		{"agent-visible-policy-fixture", "2.11.1-qdt20", 422},
		{"agent-hidden-policy-fixture", "2.11.1-qdt20", 403},
		{"agent-visible-policy-fixture", "2.11.1-qdt21", 503},
	} {
		if err := db.Exec("UPDATE agents_agent SET version=? WHERE agent_id=?", check.version, check.id).Error; err != nil {
			t.Fatal(err)
		}
		res, err := app.Test(httptest.NewRequest("GET", "/agents/"+check.id+"/security-policy/", nil))
		if err != nil {
			t.Fatal(err)
		}
		var response map[string]string
		if res.StatusCode == 422 {
			err = json.NewDecoder(res.Body).Decode(&response)
		}
		res.Body.Close()
		if res.StatusCode != check.status || err != nil || (check.status == 422 &&
			(response["code"] != "agent_update_required" || response["version"] != check.version)) {
			t.Fatalf("%s (%s): status %d, body %v, err %v", check.id, check.version, res.StatusCode, response, err)
		}
	}
}

func TestAgentSecurityPolicyPermissions(t *testing.T) {
	role := &accounts.Role{CanListAgents: true, CanListAlerts: true, CanEditAgent: true}
	p := &accounts.Principal{Role: role}
	if !agentSecurityPolicyAllowed(p, false) || agentSecurityPolicyAllowed(p, true) {
		t.Fatal("general agent editors may only read security policies")
	}
	role.CanManageAlerts = true
	if !agentSecurityPolicyAllowed(p, true) {
		t.Fatal("authorized operator should be able to edit security policy")
	}
	id := int64(1)
	p.User.AgentID = &id
	if agentSecurityPolicyAllowed(p, false) || agentSecurityPolicyAllowed(p, true) {
		t.Fatal("agent credentials must not use the operator API")
	}
}

func TestAgentSecurityPolicyRequestAndReply(t *testing.T) {
	valid := `{"enabled":true,"revision":"` + strings.Repeat("a", 64) +
		`","detection_level":2,"blocking_level":1,"disabled_features":["siem_export"]}`
	if _, err := parseAgentSecurityPolicy([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		strings.Replace(valid, `"siem_export"`, `"unknown"`, 1),
		strings.Replace(valid, `"blocking_level":1`, `"blocking_level":3`, 1),
		strings.Replace(valid, `"enabled":true`, `"other":true`, 1),
	} {
		if _, err := parseAgentSecurityPolicy([]byte(invalid)); err == nil {
			t.Fatalf("accepted an invalid update: %s", invalid)
		}
	}
	_, err := decodeAgentSecurityPolicy(map[string]any{"code": "policy_conflict", "error": "conflict"})
	var conflict *fiber.Error
	if !errors.As(err, &conflict) || conflict.Code != 409 {
		t.Fatalf("unexpected conflict result: %v", err)
	}
}
