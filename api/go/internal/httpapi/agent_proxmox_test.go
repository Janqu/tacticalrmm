package httpapi

import (
	"encoding/json"
	"testing"
	"time"
)

func TestAgentProxmoxProjection(t *testing.T) {
	raw := json.RawMessage(`{"proxmox":{"node":"pve1","version":"9.0.3","collected_at":"2026-10-02T08:00:00Z","vms":999,"guests":[{"vmid":100,"type":"qemu","name":"web","status":"running","cpu":0.25,"cpus":4},{"vmid":101,"type":"lxc","name":"dns","status":"stopped"}]}}`)
	info := agentProxmox("linux", decodeWMI(raw))
	if info == nil || info.VMs != 1 || info.Containers != 1 || len(info.Guests) != 2 || info.Guests[0].CPU != .25 {
		t.Fatalf("projection: %+v", info)
	}
	entry := agentTableEntry(&agentListRow{AgentID: "pve-agent", Plat: "linux", WMIDetail: raw}, nil, time.Now())
	if entry["proxmox"] == nil || entry["plat"] != "linux" {
		t.Fatal(entry)
	}
	if agentProxmox("windows", decodeWMI(raw)) != nil || agentProxmox("linux", nil) != nil {
		t.Fatal("false positive")
	}
	for _, bad := range []string{`null`, `{"node":"pve1"}`, `{"node":"pve1","collected_at":"2026-10-02T08:00:00Z","guests":[{"vmid":100,"type":"unknown"}]}`, `{"node":"pve1","collected_at":"2026-10-02T08:00:00Z","guests":[{"vmid":100,"type":"qemu","mem":-1}]}`} {
		if agentProxmox("linux", decodeWMI(json.RawMessage(`{"proxmox":`+bad+`}`))) != nil {
			t.Fatal("accepted", bad)
		}
	}
	partial := agentProxmox("linux", decodeWMI(json.RawMessage(`{"proxmox":{"node":"pve1","collected_at":"2026-10-02T08:00:00Z","errors":["lxc: permission denied"]}}`)))
	if partial == nil || partial.Guests == nil || len(partial.Errors) != 1 {
		t.Fatal("partial inventory hidden", partial)
	}
}
