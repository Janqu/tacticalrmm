package httpapi

import (
	"context"
	"encoding/json"
	"testing"
)

func TestBackupProxmoxValidation(t *testing.T) {
	for _, path := range []string{"proxmox://qemu/100;id", "proxmox://lxc/../100", "proxmox://qemu/99", "proxmox://qemu/0100", "proxmox://qemu/1000000000", "proxmox://node/100", "proxmox:/qemu/100"} {
		raw, _ := json.Marshal([]string{path})
		if _, problems := backupProfileValues(map[string]json.RawMessage{"paths": raw}, false); len(problems) == 0 {
			t.Fatal("accepted", path)
		}
	}
	paths := json.RawMessage(`["/etc","proxmox://qemu/100","proxmox://lxc/999999999"]`)
	values, problems := backupProfileValues(map[string]json.RawMessage{"paths": paths}, false)
	if len(problems) > 0 || len(backupList(values["paths"].(json.RawMessage))) != 3 {
		t.Fatal(values, problems)
	}
	if err := (&Server{}).backupRequireProxmox(context.Background(), "agent", paths); err == nil {
		t.Fatal("unsupported/offline agent accepted")
	}
	if err := (&Server{}).backupRequireProxmox(context.Background(), "agent", json.RawMessage(`["/etc"]`)); err != nil {
		t.Fatal("ordinary file backup requires Proxmox", err)
	}
	payload := backupJobPayload("https://rmm.example", backupProfile{Paths: paths}, 1)
	if got := payload["paths"].([]string); len(got) != 3 || got[1] != "proxmox://qemu/100" {
		t.Fatal("guest selection lost", got)
	}
}
