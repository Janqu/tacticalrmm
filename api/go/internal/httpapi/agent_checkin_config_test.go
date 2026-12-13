package httpapi

import "testing"

func TestNativeCheckinConfigPreservesLegacyTicker(t *testing.T) {
	config, err := LoadAgentCheckinConfig(func(key string) string {
		if key == "CHECKIN_SYNCMESH" {
			return "1,1"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := config.Intervals["syncmesh"]; ok {
		t.Fatal("syncmesh interval enabled for native agents")
	}
	payload := (&Server{AgentCheckin: config}).agentCheckinPayload()
	if interval, ok := payload["checkin_syncmesh"].(int); !ok || interval < 800 || interval > 1200 {
		t.Fatalf("legacy agent ticker must remain positive: %v", payload["checkin_syncmesh"])
	}
	if payload["telemetry_checkin_subject"] != true {
		t.Fatal("agents must be told to check in on <id>.checkin")
	}
}
