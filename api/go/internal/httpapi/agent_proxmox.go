package httpapi

import (
	"encoding/json"
	"time"
)

type proxmoxGuest struct {
	VMID     int     `json:"vmid"`
	Type     string  `json:"type"`
	Name     string  `json:"name"`
	Status   string  `json:"status"`
	CPUs     int     `json:"cpus"`
	CPU      float64 `json:"cpu"`
	Mem      int64   `json:"mem"`
	MaxMem   int64   `json:"maxmem"`
	MaxDisk  int64   `json:"maxdisk"`
	Uptime   int64   `json:"uptime"`
	Template int     `json:"template"`
}

type proxmoxInventory struct {
	VMs         int            `json:"vms"`
	Containers  int            `json:"containers"`
	Node        string         `json:"node"`
	Version     string         `json:"version"`
	CollectedAt time.Time      `json:"collected_at"`
	Guests      []proxmoxGuest `json:"guests"`
	Errors      []string       `json:"errors"`
}

func agentProxmox(platform string, wmi any) *proxmoxInventory {
	if platform != "linux" {
		return nil
	}
	raw, ok := wmiKey(wmi, "proxmox")
	if !ok {
		return nil
	}
	data, err := json.Marshal(raw)
	if err != nil || len(data) > 1<<20 {
		return nil
	}
	var info proxmoxInventory
	if json.Unmarshal(data, &info) != nil || info.Node == "" || len(info.Node) > 253 || len(info.Version) > 80 || info.CollectedAt.IsZero() || len(info.Guests) > 2000 || len(info.Errors) > 2003 {
		return nil
	}
	info.VMs, info.Containers = 0, 0
	seen := make(map[int]bool)
	for _, guest := range info.Guests {
		if guest.VMID < 100 || guest.VMID > 999999999 || seen[guest.VMID] || len(guest.Name) > 255 || len(guest.Status) > 40 || guest.CPUs < 0 || guest.CPU < 0 || guest.Mem < 0 || guest.MaxMem < 0 || guest.MaxDisk < 0 || guest.Uptime < 0 || (guest.Template != 0 && guest.Template != 1) {
			return nil
		}
		seen[guest.VMID] = true
		switch guest.Type {
		case "qemu":
			info.VMs++
		case "lxc":
			info.Containers++
		default:
			return nil
		}
	}
	if info.Guests == nil {
		info.Guests = []proxmoxGuest{}
	}
	if info.Errors == nil {
		info.Errors = []string{}
	}
	return &info
}
