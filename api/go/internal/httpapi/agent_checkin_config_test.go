package httpapi

import "testing"

func TestNativeCheckinConfigOmitsMeshWork(t *testing.T) {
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
	if _, ok := payload["checkin_syncmesh"]; ok {
		t.Fatal("syncmesh check-in was scheduled")
	}
}
