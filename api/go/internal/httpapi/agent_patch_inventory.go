package httpapi

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
)

type patchPackage struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Architecture     string `json:"architecture,omitempty"`
	CurrentVersion   string `json:"current_version,omitempty"`
	AvailableVersion string `json:"available_version,omitempty"`
	NeedsUpdate      bool   `json:"needs_update"`
	IsSecurityUpdate bool   `json:"is_security_update"`
	Severity         string `json:"severity,omitempty"`
	KB               string `json:"kb,omitempty"`
	SourceRepository string `json:"source_repository,omitempty"`
}

type patchRepository struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	Enabled bool   `json:"enabled"`
}

type patchInventory struct {
	AgentID               string            `json:"agent_id"`
	Platform              string            `json:"platform"`
	Supported             bool              `json:"supported"`
	ScanComplete          *bool             `json:"scan_complete"`
	CheckedAt             time.Time         `json:"checked_at"`
	PackageManager        string            `json:"package_manager"`
	MetadataSource        string            `json:"metadata_source,omitempty"`
	NeedsReboot           *bool             `json:"needs_reboot"`
	Appliance             string            `json:"appliance,omitempty"`
	Packages              []patchPackage    `json:"packages"`
	Repositories          []patchRepository `json:"repositories"`
	Error                 string            `json:"error,omitempty"`
	TransactionsSupported bool              `json:"transactions_supported"`
}

func (s *Server) registerAgentPatchInventory(app *fiber.App) {
	app.Get("/agents/:agent_id/patch-inventory/", s.authenticate, require("can_manage_winupdates"), s.agentPatchInventory)
	app.Get("/agents/:agent_id/software-inventory/", s.authenticate, requireRead("can_list_software", "can_manage_software"), s.agentSoftwareInventory)
}

func (s *Server) agentSoftwareInventory(c fiber.Ctx) error {
	return s.agentInventory(c, "softwareinventory")
}

func (s *Server) agentPatchInventory(c fiber.Ctx) error {
	return s.agentInventory(c, "patchinventory")
}

func (s *Server) agentInventory(c fiber.Ctx, command string) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if _, err := s.agentPK(c, id); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": command}, 120*time.Second)
	report, err := decodePatchInventory(id, reply, requestErr)
	if err != nil {
		return err
	}
	return c.JSON(report)
}

func decodePatchInventory(agentID string, reply any, requestErr error) (*patchInventory, error) {
	if errors.Is(requestErr, agentbus.ErrTimeout) {
		return nil, fiber.NewError(504, "Patch scan timed out. Check agent connectivity and update its version if needed.")
	}
	if errors.Is(requestErr, agentbus.ErrUnavailable) {
		return nil, fiber.NewError(503, "Agent is unavailable.")
	}
	invalid := fiber.NewError(502, "Invalid patch inventory from agent.")
	if requestErr != nil {
		return nil, invalid
	}
	if _, ok := reply.(map[string]any); !ok {
		return nil, invalid
	}
	data, err := json.Marshal(reply)
	if err != nil {
		return nil, invalid
	}
	var report patchInventory
	if json.Unmarshal(data, &report) != nil || report.AgentID != agentID || report.CheckedAt.IsZero() || report.PackageManager == "" {
		return nil, invalid
	}
	if len(report.Packages) > 100000 || len(report.Repositories) > 10000 {
		return nil, invalid
	}
	seen := map[string]bool{}
	for i := range report.Packages {
		pkg := &report.Packages[i]
		if strings.TrimSpace(pkg.Name) == "" || strings.ContainsRune(pkg.Name, 0) {
			return nil, invalid
		}
		if pkg.ID == "" {
			pkg.ID = pkg.Name + ":" + pkg.Architecture + ":" + pkg.CurrentVersion + ":" + strconv.Itoa(i)
		}
		if seen[pkg.ID] {
			return nil, invalid
		}
		seen[pkg.ID] = true
		pkg.SourceRepository = patchRepositoryLabel(pkg.SourceRepository)
	}
	for i := range report.Repositories {
		report.Repositories[i].Name = patchRepositoryLabel(report.Repositories[i].Name)
		report.Repositories[i].URL = patchRepositoryLabel(report.Repositories[i].URL)
	}
	if report.Packages == nil {
		report.Packages = []patchPackage{}
	}
	if report.Repositories == nil {
		report.Repositories = []patchRepository{}
	}
	if report.Error != "" || !report.Supported {
		complete := false
		report.ScanComplete = &complete
	}
	report.TransactionsSupported = report.Appliance == "" && (report.Platform == "windows" && report.PackageManager == "wua" || report.Platform == "linux" && (report.PackageManager == "apt" || report.PackageManager == "dnf" || report.PackageManager == "yum"))
	return &report, nil
}

func patchRepositoryLabel(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if parsed.Host != "" {
		parsed.User = nil
		parsed.RawQuery = ""
		parsed.Fragment = ""
		return parsed.String()
	}
	return raw
}
