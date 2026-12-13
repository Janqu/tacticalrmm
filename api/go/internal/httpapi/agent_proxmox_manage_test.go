package httpapi

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
)

func proxmoxStatusCode(err error) int {
	if e, ok := err.(*fiber.Error); ok {
		return e.Code
	}
	return 0
}

// Replies arrive as msgpack-decoded maps with int64 numbers and RFC 3339 times.
func TestDecodeProxmoxReplies(t *testing.T) {
	status, err := decodeProxmoxStatus(map[string]any{
		"supported": true, "node": "pve1", "version": "9.1.2", "checked_at": "2026-12-13T10:00:00Z",
		"node_status": map[string]any{"cpu": 0.25, "cpus": int64(16), "loadavg": []any{0.5, 0.4, 0.3}, "mem_used": int64(1 << 30), "mem_total": int64(64 << 30)},
		"storages":    []any{map[string]any{"id": "local-zfs", "type": "zfspool", "content": "images,rootdir", "active": true, "enabled": true, "used": int64(5), "total": int64(10)}},
		"zfs_pools":   []any{map[string]any{"name": "rpool", "health": "ONLINE", "frag": int64(3), "cksum_errors": int64(0), "last_scrub": "2026-12-08"}},
		"cluster":     map[string]any{"name": "c1", "quorate": true, "nodes": []any{map[string]any{"name": "pve1", "online": true, "local": true}}},
		"replication": []any{map[string]any{"id": "100-0", "guest": int64(100), "target": "pve2", "last_sync": nil, "fail_count": int64(1), "error": "x"}},
		"updates":     map[string]any{"count": int64(2), "security": int64(1), "packages": []any{map[string]any{"name": "pve-manager", "current": "9.1.1", "available": "9.1.2"}}},
		"disks":       []any{map[string]any{"devpath": "/dev/nvme0n1", "health": "PASSED", "wearout": int64(97)}},
		"errors":      []any{"ha: not configured"},
	}, nil)
	if err != nil || status.Node != "pve1" || status.NodeStatus.CPUs != 16 || status.NodeStatus.LoadAvg[2] != 0.3 || status.ZFSPools[0].Frag != 3 ||
		!status.Cluster.Quorate || status.Replication[0].LastSync != nil || status.Updates.Security != 1 || *status.Disks[0].Wearout != 97 || status.CheckedAt.IsZero() {
		t.Fatalf("status %+v %v", status, err)
	}
	if s, err := decodeProxmoxStatus(map[string]any{"supported": false}, nil); err != nil || s.Supported {
		t.Fatalf("unsupported %+v %v", s, err)
	}
	if _, err := decodeProxmoxStatus(map[string]any{"supported": true}, nil); proxmoxStatusCode(err) != 502 {
		t.Fatalf("missing node accepted: %v", err)
	}
	if _, err := decodeProxmoxStatus(nil, agentbus.ErrTimeout); proxmoxStatusCode(err) != 504 {
		t.Fatalf("timeout: %v", err)
	}

	guest, err := decodeProxmoxGuest(101, map[string]any{
		"supported": true, "vmid": int64(101), "type": "qemu", "name": "web", "status": "running", "uptime": int64(60),
		"config":      map[string]any{"cores": "4", "cipassword": "x", "Api_Token": "y"},
		"ips":         []any{map[string]any{"interface": "eth0", "addresses": []any{"192.0.2.5/24"}}},
		"snapshots":   []any{map[string]any{"name": "pre", "snaptime": "2026-12-12T08:00:00Z", "vmstate": true}},
		"last_backup": map[string]any{"storage": "pbs", "volid": "pbs:backup/vm/101/2026-12-12T00:00:00Z", "ctime": "2026-12-12T00:00:00Z", "size": int64(42)},
	}, nil)
	if err != nil || guest.Config["cores"] != "4" || len(guest.Config) != 1 || guest.IPs[0].Addresses[0] != "192.0.2.5/24" || !guest.Snapshots[0].VMState || guest.LastBackup.Size != 42 {
		t.Fatalf("guest %+v %v", guest, err)
	}
	if _, err := decodeProxmoxGuest(102, map[string]any{"supported": true, "vmid": int64(101), "type": "qemu"}, nil); proxmoxStatusCode(err) != 502 {
		t.Fatalf("vmid mismatch accepted: %v", err)
	}

	result, err := decodeProxmoxAction(101, "stop", map[string]any{"ok": true, "action": "stop", "vmid": int64(101), "upid": "UPID:pve1:1", "exitstatus": "OK"}, nil)
	if err != nil || !result.OK || result.ExitStatus != "OK" {
		t.Fatalf("action %+v %v", result, err)
	}
	if result, err := decodeProxmoxAction(101, "stop", map[string]any{"ok": false, "error": "template"}, nil); err != nil || result.VMID != 101 || result.Error != "template" {
		t.Fatalf("early refusal %+v %v", result, err)
	}
	if _, err := decodeProxmoxAction(101, "stop", map[string]any{"ok": true, "action": "start", "vmid": int64(101)}, nil); proxmoxStatusCode(err) != 502 {
		t.Fatalf("action mismatch accepted: %v", err)
	}
	if _, err := decodeProxmoxAction(101, "stop", map[string]any{"supported": false}, nil); proxmoxStatusCode(err) != 400 {
		t.Fatalf("unsupported host: %v", err)
	}
}

func TestValidateProxmoxAction(t *testing.T) {
	for _, in := range []proxmoxActionRequest{
		{Action: "start"}, {Action: "shutdown", Timeout: 600}, {Action: "snapshot_create", Snapshot: "pre-update_1", Description: "vor Update", VMState: true},
		{Action: "snapshot_rollback", Snapshot: "ab"}, {Action: "snapshot_delete", Snapshot: "ab"},
	} {
		if err := validateProxmoxAction(in); err != nil {
			t.Errorf("%+v rejected: %v", in, err)
		}
	}
	for _, in := range []proxmoxActionRequest{
		{Action: "destroy"}, {Action: ""}, {Action: "snapshot_create"}, {Action: "snapshot_create", Snapshot: "1abc"}, {Action: "snapshot_create", Snapshot: "a"},
		{Action: "snapshot_create", Snapshot: "a" + strings.Repeat("b", 40)}, {Action: "snapshot_delete", Snapshot: "a;rm"},
		{Action: "start", Snapshot: "abc"}, {Action: "snapshot_rollback", Snapshot: "abc", VMState: true}, {Action: "reboot", Description: "x"},
		{Action: "snapshot_create", Snapshot: "abc", Description: strings.Repeat("ä", 501)}, {Action: "shutdown", Timeout: 601}, {Action: "shutdown", Timeout: -1}, {Action: "stop", Timeout: 10},
	} {
		if err := validateProxmoxAction(in); proxmoxStatusCode(err) != 400 {
			t.Errorf("%+v accepted: %v", in, err)
		}
	}
}

// can_reboot_agents covers power actions and snapshot_create; rollback and
// delete are refused before the agent is contacted unless the user is an admin.
func TestProxmoxActionPermissionSplit(t *testing.T) {
	s := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	run := func(p *accounts.Principal, body string) int {
		app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
		app.Post("/agents/:agent_id/proxmox/guests/:vmid/actions/", func(c fiber.Ctx) error {
			c.Locals("principal", p)
			return c.Next()
		}, require("can_reboot_agents"), s.agentProxmoxAction)
		req := httptest.NewRequest("POST", "/agents/agent-visible-abcdefghijklmnop/proxmox/guests/101/actions/", strings.NewReader(body))
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	operator := &accounts.Principal{User: accounts.User{Username: "op"}, Role: &accounts.Role{ID: 2, CanRebootAgents: true}}
	viewer := &accounts.Principal{User: accounts.User{Username: "view"}, Role: &accounts.Role{ID: 3, CanListAgents: true}}
	for _, action := range []string{"snapshot_rollback", "snapshot_delete"} {
		if code := run(operator, `{"action":"`+action+`","snapshot":"pre"}`); code != 403 {
			t.Errorf("operator %s: %d, want 403", action, code)
		}
	}
	if code := run(viewer, `{"action":"start"}`); code != 403 {
		t.Errorf("viewer start: %d, want 403", code)
	}
	if code := run(operator, `{"action":"snapshot_create","snapshot":"1"}`); code != 400 {
		t.Errorf("invalid snapshot: %d, want 400", code)
	}
	if code := run(operator, `not json`); code != 400 {
		t.Errorf("invalid body: %d, want 400", code)
	}
	for _, p := range []*accounts.Principal{
		{User: accounts.User{IsSuperuser: true}}, {Role: &accounts.Role{ID: 1, IsSuperuser: true}},
	} {
		if !wazuhAdmin(p) || !p.Can("can_reboot_agents") {
			t.Errorf("admin %+v not allowed", p)
		}
	}
	if wazuhAdmin(operator) {
		t.Error("operator counted as admin")
	}
}

func TestProxmoxRouteTimeouts(t *testing.T) {
	agent := "/agents/agent-visible-abcdefghijklmnop/proxmox/"
	for _, item := range []struct {
		method, path string
		want         time.Duration
	}{
		{"GET", agent + "status/", 70 * time.Second}, {"GET", agent + "guests/101/", 70 * time.Second},
		{"POST", agent + "guests/101/actions/", 190 * time.Second}, {"GET", agent + "guests/101/actions/", 30 * time.Second},
		{"POST", agent + "status/", 30 * time.Second}, {"PUT", agent + "guests/101/actions/", 30 * time.Second},
	} {
		if got := timeoutForRequest(item.method, item.path); got != item.want {
			t.Errorf("%s %s: %v, want %v", item.method, item.path, got, item.want)
		}
	}
	if proxmoxActionWait >= 190*time.Second {
		t.Fatal("action wait must end before the route deadline")
	}
}
