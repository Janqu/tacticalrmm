package httpapi

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/pep440"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) registerAgentVersions(app *fiber.App) {
	s.registerAgentRollout(app)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/agents/versions/", s.authenticate, requireRead("can_list_agents", "can_edit_agent"), s.agentVersions)
	app.Post("/agents/update/", s.authenticate, require("can_update_agents"), s.agentUpdate)
}

func (s *Server) agentVersions(c fiber.Ctx) error {
	if c.Method() == fiber.MethodHead {
		return fiber.NewError(405, `Method "HEAD" not allowed.`)
	}
	agents := []struct {
		ID       int64  `json:"id"`
		Hostname string `json:"hostname"`
		AgentID  string `json:"agent_id"`
		Client   string `json:"client"`
		Site     string `json:"site"`
	}{}
	db := s.DB.WithContext(c.Context()).Table("agents_agent a").
		Joins("JOIN clients_site s ON s.id = a.site_id").
		Joins("JOIN clients_client cl ON cl.id = s.client_id")
	if err := agentScope(db, c).Select("a.id,a.hostname,a.agent_id,cl.name AS client,s.name AS site").Scan(&agents).Error; err != nil {
		return err
	}
	p := principal(c)
	return c.JSON(fiber.Map{"versions": []string{s.LatestAgentVersion}, "agents": agents, "rollout_admin": p.User.IsSuperuser || (p.Role != nil && p.Role.IsSuperuser)})
}

type agentUpdateRequest struct {
	AgentIDs []string `json:"agent_ids"`
	Version  string   `json:"version"`
}

type agentUpdateTarget struct {
	PK      int64  `gorm:"column:id"`
	AgentID string `gorm:"column:agent_id"`
	Version string `gorm:"column:version"`
	Plat    string `gorm:"column:plat"`
	GoArch  string `gorm:"column:goarch"`
}

func (s *Server) agentUpdate(c fiber.Ctx) error {
	var publish func(context.Context, string, map[string]any, time.Duration) error
	if s.NATS != nil {
		publish = acknowledgedAgentUpdate{s.NATS}.Publish
	}
	return s.agentUpdateWithPublisher(c, publish, loadAgentUpdateManifest)
}

func (s *Server) agentUpdateWithPublisher(c fiber.Ctx, publish func(context.Context, string, map[string]any, time.Duration) error, manifest func(context.Context, string, string) (map[string]string, error)) error {
	var in agentUpdateRequest
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "Invalid agent update request.")
	}
	version := strings.TrimSpace(in.Version)
	if version == "" {
		version = s.LatestAgentVersion
	}
	if version != s.LatestAgentVersion {
		return fiber.NewError(400, "Only the published agent version can be installed.")
	}
	if _, ok := agentUpdateVersion(version); !ok {
		return fiber.NewError(503, "Invalid published agent version.")
	}
	queued, skipped, deferred := 0, 0, 0
	if len(in.AgentIDs) == 0 {
		return c.JSON(fiber.Map{"queued": queued, "skipped": skipped})
	}
	base, err := installerURL(s.AgentArtifactBaseURL)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(base, "https://") {
		return fiber.NewError(503, "Agent updates require an HTTPS artifact URL.")
	}
	targets := []agentUpdateTarget{}
	db := s.DB.WithContext(c.Context()).Table("agents_agent a").Joins("JOIN clients_site s ON s.id = a.site_id")
	err = agentScope(db, c).
		Where("a.agent_id IN ?", in.AgentIDs).
		Select("a.id,a.agent_id,a.version,a.plat,a.goarch").
		Scan(&targets).Error
	if err != nil {
		return err
	}
	var hashes map[string]string
	deliveryCtx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
	defer cancel()
	for _, target := range targets {
		if !agentUpdateOlder(target.Version, version) {
			skipped++
			continue
		}
		name, err := qdtAgentArtifactName(version, target.Plat, target.GoArch)
		if err != nil {
			skipped++
			continue
		}
		if publish == nil {
			return fiber.NewError(503, "Agent messaging is not configured.")
		}
		if hashes == nil {
			hashes, err = manifest(c.Context(), base, version)
			if err != nil {
				return fiber.NewError(503, "Published agent checksums could not be verified. No update was dispatched for this agent.")
			}
		}
		name, err = publishedAgentArtifact(hashes, version, target.Plat, target.GoArch, false)
		if err != nil {
			return fiber.NewError(503, "The published agent package has no verified checksum.")
		}
		payload := map[string]any{
			"func": "agentupdate",
			"payload": map[string]string{
				"url":       base + "/" + name,
				"version":   version,
				"inno":      name,
				"sha256":    hashes[name],
				"signature": agentUpdateSignature(hashes, name),
			},
		}
		details, err := json.Marshal(payload["payload"])
		if err != nil {
			return err
		}
		claimed := false
		if err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			blocked, err := rolloutBlocksUpdates(tx)
			if err != nil {
				return err
			}
			if blocked {
				return fiber.NewError(409, "A protected rollout is active or paused. Use the rollout controls.")
			}
			agent, err := readRow(tx, "agents_agent", target.PK, true)
			if err != nil {
				return err
			}
			if !agentUpdateOlder(checkResultText(agent["version"]), version) {
				return nil
			}
			if !agentUpdateOSCompatible(checkResultText(agent["plat"]), checkResultText(agent["operating_system"])) {
				return nil
			}
			now := time.Now().UTC()
			pendingID, due, err := pendingAgentUpdateDue(tx, target.PK, now)
			if err != nil {
				return err
			}
			if !due {
				return nil
			}
			claimed, err = claimAgentUpdate(tx, target.PK, pendingID, details, now)
			return err
		}); err != nil {
			return err
		}
		if !claimed {
			skipped++
			continue
		}
		queued++
		if deliveryCtx.Err() != nil || publish(deliveryCtx, target.AgentID, payload, 5*time.Second) != nil {
			// All selected agents still get durable claims when one is unreachable.
			deferred++
		}
	}
	return c.JSON(fiber.Map{"queued": queued, "skipped": skipped, "deferred": deferred})
}

var agentUpdateVersionPattern = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:-qdt([0-9]+))?$`)

func agentCompatibilityVersion(value string) (pep440.Version, error) {
	value = strings.TrimSpace(value)
	if parts := agentUpdateVersionPattern.FindStringSubmatch(value); parts != nil && parts[4] != "" {
		if _, valid := agentUpdateVersion(value); valid {
			value = strings.Join(parts[1:4], ".")
		}
	}
	return pep440.Parse(value)
}

// QDT revisions are newer builds of the same release, not SemVer prereleases.
func agentUpdateVersion(value string) ([4]uint64, bool) {
	var result [4]uint64
	parts := agentUpdateVersionPattern.FindStringSubmatch(value)
	if parts == nil {
		return result, false
	}
	for i, part := range parts[1:] {
		if part == "" {
			continue
		}
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return result, false
		}
		result[i] = n
	}
	return result, true
}

func agentUpdateOlder(current, target string) bool {
	a, validA := agentUpdateVersion(current)
	b, validB := agentUpdateVersion(target)
	if !validA || !validB {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func qdtAgentArtifactName(version, platform, arch string) (string, error) {
	if arch == "" {
		return "", fiber.NewError(400, "Agent architecture is missing.")
	}
	name := "qdt-rmm-agent-" + platform + "-" + arch
	switch platform {
	case "windows":
		if arch != "amd64" && arch != "386" {
			return "", fiber.NewError(400, "Unsupported Windows agent architecture.")
		}
		return "tacticalagent-v" + version + "-windows-" + arch + ".exe", nil
	case "linux", "darwin", "freebsd":
		if arch != "amd64" && arch != "arm64" {
			return "", fiber.NewError(400, "Unsupported agent architecture.")
		}
		return name, nil
	default:
		return "", fiber.NewError(400, "Unsupported agent platform.")
	}
}
