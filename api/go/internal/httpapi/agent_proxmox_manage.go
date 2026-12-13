package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
)

// Live Proxmox VE host management through the agent (NATS proxmoxstatus,
// proxmoxguest, proxmoxaction). The agent runs pvesh locally; the API only
// validates, scopes and audits.

type proxmoxNodeStatus struct {
	CPU         float64    `json:"cpu"`
	CPUs        int        `json:"cpus"`
	LoadAvg     [3]float64 `json:"loadavg"`
	MemUsed     int64      `json:"mem_used"`
	MemTotal    int64      `json:"mem_total"`
	SwapUsed    int64      `json:"swap_used"`
	SwapTotal   int64      `json:"swap_total"`
	RootfsUsed  int64      `json:"rootfs_used"`
	RootfsTotal int64      `json:"rootfs_total"`
	Uptime      int64      `json:"uptime"`
	Kernel      string     `json:"kernel"`
}

type proxmoxStorage struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Content string `json:"content"`
	Shared  bool   `json:"shared"`
	Active  bool   `json:"active"`
	Enabled bool   `json:"enabled"`
	Used    int64  `json:"used"`
	Total   int64  `json:"total"`
}

type proxmoxZFSPool struct {
	Name        string `json:"name"`
	Health      string `json:"health"`
	Size        int64  `json:"size"`
	Alloc       int64  `json:"alloc"`
	Free        int64  `json:"free"`
	Frag        int    `json:"frag"`
	ReadErrors  int64  `json:"read_errors"`
	WriteErrors int64  `json:"write_errors"`
	CksumErrors int64  `json:"cksum_errors"`
	LastScrub   string `json:"last_scrub"`
	ScrubErrors int64  `json:"scrub_errors"`
}

type proxmoxClusterNode struct {
	Name   string `json:"name"`
	Online bool   `json:"online"`
	Local  bool   `json:"local"`
}

type proxmoxCluster struct {
	Name    string               `json:"name"`
	Quorate bool                 `json:"quorate"`
	Nodes   []proxmoxClusterNode `json:"nodes"`
}

type proxmoxHA struct {
	SID          string `json:"sid"`
	State        string `json:"state"`
	Node         string `json:"node"`
	RequestState string `json:"request_state"`
}

type proxmoxReplication struct {
	ID        string     `json:"id"`
	Guest     int        `json:"guest"`
	Target    string     `json:"target"`
	LastSync  *time.Time `json:"last_sync"`
	FailCount int        `json:"fail_count"`
	Error     string     `json:"error"`
}

type proxmoxSubscription struct {
	Status  string `json:"status"`
	Level   string `json:"level"`
	NextDue string `json:"next_due"`
}

type proxmoxPackage struct {
	Name      string `json:"name"`
	Current   string `json:"current"`
	Available string `json:"available"`
}

type proxmoxUpdates struct {
	Count     int              `json:"count"`
	Security  int              `json:"security"`
	Packages  []proxmoxPackage `json:"packages"`
	CheckedAt *time.Time       `json:"checked_at"`
}

type proxmoxDisk struct {
	DevPath string `json:"devpath"`
	Model   string `json:"model"`
	Serial  string `json:"serial"`
	Type    string `json:"type"`
	Size    int64  `json:"size"`
	Health  string `json:"health"`
	Wearout *int   `json:"wearout"`
}

type proxmoxStatus struct {
	Supported    bool                 `json:"supported"`
	Node         string               `json:"node,omitempty"`
	Version      string               `json:"version,omitempty"`
	CheckedAt    *time.Time           `json:"checked_at,omitempty"`
	NodeStatus   *proxmoxNodeStatus   `json:"node_status,omitempty"`
	Storages     []proxmoxStorage     `json:"storages"`
	ZFSPools     []proxmoxZFSPool     `json:"zfs_pools"`
	Cluster      *proxmoxCluster      `json:"cluster"`
	HA           []proxmoxHA          `json:"ha"`
	Replication  []proxmoxReplication `json:"replication"`
	Subscription *proxmoxSubscription `json:"subscription"`
	Updates      *proxmoxUpdates      `json:"updates"`
	Disks        []proxmoxDisk        `json:"disks"`
	Errors       []string             `json:"errors"`
}

type proxmoxGuestDisk struct {
	Key     string `json:"key"`
	Storage string `json:"storage"`
	Volume  string `json:"volume"`
	Size    string `json:"size"`
}

type proxmoxGuestNetwork struct {
	Key      string `json:"key"`
	Model    string `json:"model"`
	MAC      string `json:"mac"`
	Bridge   string `json:"bridge"`
	VLAN     string `json:"vlan"`
	Firewall bool   `json:"firewall"`
}

type proxmoxGuestIP struct {
	Interface string   `json:"interface"`
	MAC       string   `json:"mac"`
	Addresses []string `json:"addresses"`
}

type proxmoxSnapshot struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	SnapTime    *time.Time `json:"snaptime"`
	Parent      string     `json:"parent"`
	VMState     bool       `json:"vmstate"`
}

type proxmoxBackupVolume struct {
	Storage string    `json:"storage"`
	VolID   string    `json:"volid"`
	CTime   time.Time `json:"ctime"`
	Size    int64     `json:"size"`
}

type proxmoxGuestDetail struct {
	Supported    bool                  `json:"supported"`
	VMID         int                   `json:"vmid,omitempty"`
	Type         string                `json:"type,omitempty"`
	Name         string                `json:"name,omitempty"`
	Status       string                `json:"status,omitempty"`
	Uptime       int64                 `json:"uptime"`
	Config       map[string]string     `json:"config"`
	Disks        []proxmoxGuestDisk    `json:"disks"`
	Networks     []proxmoxGuestNetwork `json:"networks"`
	IPs          []proxmoxGuestIP      `json:"ips"`
	AgentEnabled bool                  `json:"agent_enabled"`
	AgentRunning bool                  `json:"agent_running"`
	Snapshots    []proxmoxSnapshot     `json:"snapshots"`
	LastBackup   *proxmoxBackupVolume  `json:"last_backup"`
	Errors       []string              `json:"errors"`
}

type proxmoxActionResult struct {
	OK         bool   `json:"ok"`
	Action     string `json:"action"`
	VMID       int    `json:"vmid"`
	UPID       string `json:"upid"`
	ExitStatus string `json:"exitstatus"`
	Log        string `json:"log"`
	Error      string `json:"error"`
}

type proxmoxActionRequest struct {
	Action      string `json:"action"`
	Snapshot    string `json:"snapshot"`
	Description string `json:"description"`
	VMState     bool   `json:"vmstate"`
	Timeout     int    `json:"timeout"`
}

var (
	proxmoxSnapshotName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{1,39}$`)
	proxmoxSecretKey    = regexp.MustCompile(`(?i)password|cipassword|sshkeys|secret|token`)
	proxmoxActions      = map[string]bool{"start": true, "shutdown": true, "reboot": true, "stop": true,
		"snapshot_create": true, "snapshot_rollback": true, "snapshot_delete": true}
)

// The server WriteTimeout is 200 s, so an action reply is awaited at most this
// long; the Proxmox task keeps running on the host afterwards.
const proxmoxActionWait = 185 * time.Second

func (s *Server) registerAgentProxmox(app *fiber.App) {
	read := requireRead("can_list_agents", "can_edit_agent")
	app.Get("/agents/:agent_id/proxmox/status/", s.authenticate, read, s.agentProxmoxStatus)
	app.Get("/agents/:agent_id/proxmox/guests/:vmid/", s.authenticate, read, s.agentProxmoxGuest)
	// Same permission as agent reboot; rollback and delete additionally need an admin.
	app.Post("/agents/:agent_id/proxmox/guests/:vmid/actions/", s.authenticate, require("can_reboot_agents"), s.agentProxmoxAction)
}

func proxmoxVMID(c fiber.Ctx) (int, error) {
	raw := c.Params("vmid")
	vmid, err := strconv.Atoi(raw)
	if err != nil || strings.Trim(raw, "0123456789") != "" || vmid < 100 || vmid > 999999999 {
		return 0, fiber.NewError(400, "Ungültige VMID (100 bis 999999999).")
	}
	return vmid, nil
}

func (s *Server) agentProxmoxStatus(c fiber.Ctx) error {
	id, _, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "proxmoxstatus"}, 60*time.Second)
	status, err := decodeProxmoxStatus(reply, requestErr)
	if err != nil {
		return err
	}
	return c.JSON(status)
}

func (s *Server) agentProxmoxGuest(c fiber.Ctx) error {
	vmid, err := proxmoxVMID(c)
	if err != nil {
		return err
	}
	id, _, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "proxmoxguest", "payload": map[string]any{"vmid": vmid}}, 60*time.Second)
	guest, err := decodeProxmoxGuest(vmid, reply, requestErr)
	if err != nil {
		return err
	}
	return c.JSON(guest)
}

func (s *Server) agentProxmoxAction(c fiber.Ctx) error {
	vmid, err := proxmoxVMID(c)
	if err != nil {
		return err
	}
	var in proxmoxActionRequest
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return fiber.NewError(400, "Ungültige Anfrage.")
	}
	if err := validateProxmoxAction(in); err != nil {
		return err
	}
	if proxmoxAdminAction(in.Action) && !wazuhAdmin(principal(c)) {
		return fiber.NewError(403, "Snapshots zurücksetzen oder löschen dürfen nur Administratoren.")
	}
	id, hostname, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	payload := map[string]any{"vmid": vmid, "action": in.Action}
	if in.Snapshot != "" {
		payload["snapshot"] = in.Snapshot
	}
	if in.Description != "" {
		payload["description"] = in.Description
	}
	if in.VMState {
		payload["vmstate"] = true
	}
	if in.Timeout > 0 {
		payload["timeout"] = in.Timeout
	}
	// A lost reply cannot prove the action did not run; never retry.
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "proxmoxaction", "payload": payload}, proxmoxActionWait)
	result, decodeErr := decodeProxmoxAction(vmid, in.Action, reply, requestErr)
	outcome := map[string]any{"vmid": vmid, "action": in.Action, "snapshot": in.Snapshot}
	if result != nil {
		outcome["ok"], outcome["upid"], outcome["exitstatus"], outcome["error"] = result.OK, result.UPID, result.ExitStatus, result.Error
	} else {
		outcome["error"] = decodeErr.Error()
	}
	username := principal(c).User.Username
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: username, Agent: &hostname, AgentID: &id, ObjectType: "agent", Action: "execution",
		Message: fmt.Sprintf("%s ran Proxmox action %s on guest %d of %s", username, in.Action, vmid, hostname), AfterValue: outcome}); err != nil {
		return err
	}
	if decodeErr != nil {
		return decodeErr
	}
	return c.JSON(result)
}

func proxmoxAdminAction(action string) bool {
	return action == "snapshot_rollback" || action == "snapshot_delete"
}

func validateProxmoxAction(in proxmoxActionRequest) error {
	if !proxmoxActions[in.Action] {
		return fiber.NewError(400, "Unbekannte Aktion. Erlaubt: start, shutdown, reboot, stop, snapshot_create, snapshot_rollback, snapshot_delete.")
	}
	snapshot := strings.HasPrefix(in.Action, "snapshot_")
	if snapshot && !proxmoxSnapshotName.MatchString(in.Snapshot) {
		return fiber.NewError(400, "Ungültiger Snapshot-Name: 2 bis 40 Zeichen, beginnt mit einem Buchstaben, danach nur Buchstaben, Ziffern, _ und -.")
	}
	if !snapshot && in.Snapshot != "" {
		return fiber.NewError(400, "Ein Snapshot-Name ist nur bei Snapshot-Aktionen erlaubt.")
	}
	if in.Action != "snapshot_create" && (in.Description != "" || in.VMState) {
		return fiber.NewError(400, "Beschreibung und RAM-Zustand sind nur beim Anlegen eines Snapshots erlaubt.")
	}
	if len([]rune(in.Description)) > 500 || strings.ContainsRune(in.Description, 0) {
		return fiber.NewError(400, "Die Beschreibung darf höchstens 500 Zeichen lang sein.")
	}
	if in.Timeout != 0 && (in.Action != "shutdown" || in.Timeout < 1 || in.Timeout > 600) {
		return fiber.NewError(400, "Ein Timeout (1 bis 600 Sekunden) ist nur beim Herunterfahren erlaubt.")
	}
	return nil
}

// proxmoxReply maps transport errors and decodes the msgpack reply map via JSON.
func proxmoxReply(reply any, requestErr error, target any) error {
	if errors.Is(requestErr, agentbus.ErrTimeout) {
		return fiber.NewError(504, "Der Agent hat nicht rechtzeitig geantwortet. Eine gestartete Aktion kann auf dem Host weiterlaufen.")
	}
	if errors.Is(requestErr, agentbus.ErrUnavailable) {
		return fiber.NewError(503, "Agent is unavailable.")
	}
	invalid := fiber.NewError(502, "Ungültige Proxmox-Antwort vom Agent. Bitte Agent aktualisieren.")
	if requestErr != nil {
		return invalid
	}
	if _, ok := reply.(map[string]any); !ok {
		return invalid
	}
	data, err := json.Marshal(reply)
	if err != nil || json.Unmarshal(data, target) != nil {
		return invalid
	}
	return nil
}

func decodeProxmoxStatus(reply any, requestErr error) (*proxmoxStatus, error) {
	var status proxmoxStatus
	if err := proxmoxReply(reply, requestErr, &status); err != nil {
		return nil, err
	}
	if !status.Supported {
		return &proxmoxStatus{Errors: status.Errors}, nil
	}
	if status.Node == "" || len(status.Node) > 253 || status.CheckedAt == nil || len(status.Storages) > 1000 || len(status.ZFSPools) > 1000 ||
		len(status.HA) > 10000 || len(status.Replication) > 10000 || len(status.Disks) > 1000 || len(status.Errors) > 1000 ||
		status.Updates != nil && len(status.Updates.Packages) > 200 {
		return nil, fiber.NewError(502, "Ungültige Proxmox-Antwort vom Agent. Bitte Agent aktualisieren.")
	}
	return &status, nil
}

func decodeProxmoxGuest(vmid int, reply any, requestErr error) (*proxmoxGuestDetail, error) {
	var guest proxmoxGuestDetail
	if err := proxmoxReply(reply, requestErr, &guest); err != nil {
		return nil, err
	}
	if !guest.Supported {
		return &proxmoxGuestDetail{Errors: guest.Errors}, nil
	}
	if guest.VMID != vmid || guest.Type != "qemu" && guest.Type != "lxc" || len(guest.Config) > 1000 || len(guest.Snapshots) > 1000 {
		return nil, fiber.NewError(502, "Ungültige Proxmox-Antwort vom Agent. Bitte Agent aktualisieren.")
	}
	// The agent already drops secrets; repeat it so an old or faulty agent cannot leak them.
	for key := range guest.Config {
		if proxmoxSecretKey.MatchString(key) {
			delete(guest.Config, key)
		}
	}
	return &guest, nil
}

func decodeProxmoxAction(vmid int, action string, reply any, requestErr error) (*proxmoxActionResult, error) {
	if m, ok := reply.(map[string]any); ok && requestErr == nil && m["supported"] == false {
		return nil, fiber.NewError(400, "Dieser Agent läuft nicht auf einem Proxmox-VE-Host.")
	}
	var result proxmoxActionResult
	if err := proxmoxReply(reply, requestErr, &result); err != nil {
		return nil, err
	}
	// An early agent-side refusal may leave vmid and action empty.
	if result.VMID != vmid && result.VMID != 0 || result.Action != action && result.Action != "" || len(result.Log) > 64<<10+4096 {
		return nil, fiber.NewError(502, "Ungültige Proxmox-Antwort vom Agent. Bitte Agent aktualisieren.")
	}
	result.VMID, result.Action = vmid, action
	return &result, nil
}
