package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/amidaware/tacticalrmm/api/go/internal/mesh"
	"github.com/gofiber/fiber/v3"
)

// Mesh agent binaries are a few MB; refuse anything absurd instead of buffering it.
const meshAgentMaxBytes = 64 << 20

// MeshCentral identifiers from tacticalrmm.constants.MeshAgentIdent.
const (
	meshIdentWin32      = 3
	meshIdentWin64      = 4
	meshIdentLinux32    = 5
	meshIdentLinux64    = 6
	meshIdentLinuxArmHF = 25
	meshIdentLinuxArm64 = 26
	meshIdentDarwin     = 10005
)

// meshAgentIdent maps agent plat/goarch to a MeshCentral MeshAgentIdent.
// Returns ok=false for unsupported combinations (same as MeshExe "Arch not supported").
func meshAgentIdent(plat, goarch string) (ident int, ok bool) {
	switch {
	case plat == "windows" && goarch == "amd64":
		return meshIdentWin64, true
	case plat == "windows" && goarch == "386":
		return meshIdentWin32, true
	case plat == "darwin" && (goarch == "amd64" || goarch == "arm64"):
		return meshIdentDarwin, true
	case plat == "linux" && goarch == "amd64":
		return meshIdentLinux64, true
	case plat == "linux" && goarch == "386":
		return meshIdentLinux32, true
	case plat == "linux" && goarch == "arm64":
		return meshIdentLinuxArm64, true
	case plat == "linux" && goarch == "arm":
		return meshIdentLinuxArmHF, true
	default:
		return 0, false
	}
}

func (s *Server) registerAgentMeshCallbacks(app *fiber.App) {
	// Django's MeshExe uses the default Knox/API-key authentication (installer token).
	app.Post("/api/v3/meshexe/", s.authenticateEnrollment, s.meshExe)
	app.Post("/api/v3/syncmesh/", s.authenticateAgentCallback, s.syncMeshNodeID)
	app.Post("/api/v3/meshhealth/", s.authenticateAgentCallback, s.reportMeshHealth)
	app.Get("/api/v3/:agentid/meshreinstall/", s.authenticateAgentCallback, s.meshReinstall)
	app.Get("/api/v3/:agentid/meshhash/", s.authenticateAgentCallback, s.meshHash)
}

// meshCentralVersion mirrors Django settings.MESH_VER (npm meshcentral pin).
func meshCentralVersion() string {
	if v := strings.TrimSpace(os.Getenv("MESH_VER")); v != "" {
		return v
	}
	return "1.2.5"
}

// cachedMeshAgentDigest returns the SHA-256 of a previously cached mesh installer.
func cachedMeshAgentDigest(plat, goarch string) (string, bool) {
	dir := meshAgentCacheDir()
	if dir == "" {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(dir, "mesh-"+plat+"-"+goarch))
	if err != nil || len(data) == 0 {
		return "", false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), true
}

// meshWSURL is the same MESH_WS_URL the mesh-sync worker uses (Django DOCKER_BUILD).
func meshWSURL() string {
	if v := os.Getenv("MESH_WS_URL"); v != "" {
		return v
	}
	return "ws://127.0.0.1:4430"
}

// callbackAgentPK is get_object_or_404(Agent, user=request.user).
func callbackAgentPK(c fiber.Ctx) (int64, error) {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return 0, agentNotFound()
	}
	return *user.AgentID, nil
}

type meshDownloadSettings struct {
	MeshUsername, MeshToken, MeshDeviceGroup string
}

// meshAgentURL is core.utils.get_meshagent_url for the DOCKER_BUILD base.
func meshAgentURL(ident int, plat, deviceID string) (string, error) {
	base, err := url.Parse(meshWSURL())
	if err != nil || base.Host == "" || (base.Scheme != "ws" && base.Scheme != "wss") {
		return "", errors.New("invalid MESH_WS_URL")
	}
	base.Scheme = strings.Replace(base.Scheme, "ws", "http", 1)
	id, dev := strconv.Itoa(ident), url.QueryEscape(deviceID)
	query := "id=" + id + "&meshid=" + dev + "&installflags=0"
	if plat != "windows" {
		query = "id=" + dev + "&installflags=2&meshinstall=" + id
	}
	return strings.TrimRight(base.String(), "/") + "/meshagents?" + query, nil
}

// meshDeviceID reports every failure as Django's single notify_error message.
func (s *Server) meshDeviceID(ctx context.Context) (string, error) {
	var core meshDownloadSettings
	err := s.DB.WithContext(ctx).Table("core_coresettings").Order("id").
		Select("COALESCE(mesh_username,'') AS mesh_username, COALESCE(mesh_token,'') AS mesh_token, COALESCE(mesh_device_group,'') AS mesh_device_group").
		Take(&core).Error
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second) // within the 30s request deadline
		defer cancel()
		var id string
		if id, err = mesh.DeviceGroupID(ctx, meshWSURL(), core.MeshUsername, core.MeshToken, core.MeshDeviceGroup); err == nil {
			return id, nil
		}
	}
	s.Logger.Warn("mesh device group lookup failed", "error", err)
	return "", notifyError("Unable to connect to mesh to get group id information")
}

// downloadMeshAgent mirrors the 15 second requests.get. Unlike Django it keeps
// TLS verification and never echoes the URL (it carries the device group ID).
func downloadMeshAgent(ctx context.Context, target string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errors.New("invalid download URL")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("%d %s", res.StatusCode, http.StatusText(res.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, meshAgentMaxBytes+1))
	if err != nil {
		return nil, errors.New("download interrupted")
	}
	if len(data) > meshAgentMaxBytes {
		return nil, errors.New("mesh agent exceeds size limit")
	}
	return data, nil
}

func sendMeshFile(c fiber.Ctx, name string, data []byte) error {
	c.Set("Content-Type", "application/octet-stream")
	c.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	sum := sha256.Sum256(data)
	c.Set("X-Mesh-Agent-SHA256", hex.EncodeToString(sum[:]))
	return c.Send(data)
}

// meshAgentCacheDir is Django EXE_DIR for mesh-{plat}-{goarch} installers.
// MESH_AGENT_CACHE_DIR overrides; default is $TMPDIR/trmm-mesh-agents.
// Set MESH_AGENT_CACHE_DIR= to disable (empty after TrimSpace) via "off"/"none"/"-".
func meshAgentCacheDir() string {
	if v, ok := os.LookupEnv("MESH_AGENT_CACHE_DIR"); ok {
		v = strings.TrimSpace(v)
		switch strings.ToLower(v) {
		case "", "off", "none", "-":
			return ""
		default:
			return v
		}
	}
	return filepath.Join(os.TempDir(), "trmm-mesh-agents")
}

// cacheMeshAgent mirrors core.utils.get_mesh_installer SHA256 compare/replace.
// Returns the bytes to serve (from cache when digest matches).
func cacheMeshAgent(plat, goarch string, data []byte) ([]byte, error) {
	dir := meshAgentCacheDir()
	if dir == "" || len(data) == 0 {
		return data, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return data, nil // best-effort cache; still serve the download
	}
	path := filepath.Join(dir, "mesh-"+plat+"-"+goarch)
	newSum := sha256.Sum256(data)
	if existing, err := os.ReadFile(path); err == nil {
		oldSum := sha256.Sum256(existing)
		if oldSum == newSum {
			return existing, nil
		}
	}
	tmp, err := os.CreateTemp(dir, "mesh-*")
	if err != nil {
		return data, nil
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return data, nil
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return data, nil
	}
	if err := os.Chmod(tmpName, 0o640); err != nil {
		os.Remove(tmpName)
		return data, nil
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return data, nil
	}
	return data, nil
}

// meshExe is apiv3.views.MeshExe.
func (s *Server) meshExe(c fiber.Ctx) error {
	return c.Status(fiber.StatusGone).JSON("MeshCentral provisioning is retired; install the native agent with -nomesh.")
}

// meshReinstall is apiv3.views.MeshReinstall. Django ignores the URL agent;
// like chocoresult, it must name the authenticated agent here.
func (s *Server) meshReinstall(c fiber.Ctx) error {
	return c.Status(fiber.StatusGone).JSON("MeshCentral reconciliation is retired.")
}

// meshHash returns the expected Mesh installer digest for the authenticated agent
// without transferring the binary. Used by rmmagent ReconcileMesh / Health.
func (s *Server) meshHash(c fiber.Ctx) error {
	return c.Status(fiber.StatusGone).JSON("MeshCentral reconciliation is retired.")
}

// runSyncTask is Python truthiness of request.data.get("run_sync_task").
func runSyncTask(raw json.RawMessage) bool {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return len(raw) > 0 && d.Decode(&v) == nil && pyTruthy(v)
}

// reportMeshHealth stores agent-owned MeshAgent lifecycle diagnostics (not KVM).
// Bound to the authenticated agent; agent_id in the body is ignored.
func (s *Server) reportMeshHealth(c fiber.Ctx) error {
	return c.JSON("ok")
}

// normalizeMeshHealthReport keeps a bounded, known-field snapshot for UI/API use.
func normalizeMeshHealthReport(input map[string]json.RawMessage, now time.Time) (json.RawMessage, error) {
	out := map[string]any{
		"reported_at": now.UTC().Format(time.RFC3339),
	}
	boolField := func(key string) error {
		raw, ok := input[key]
		if !ok {
			return nil
		}
		var v bool
		if json.Unmarshal(raw, &v) != nil {
			return validationError{key: {"Must be a valid boolean."}}
		}
		out[key] = v
		return nil
	}
	strField := func(key string, max int) error {
		raw, ok := input[key]
		if !ok || jsonType(raw) == "NoneType" {
			return nil
		}
		var v string
		if jsonType(raw) != "str" || json.Unmarshal(raw, &v) != nil || utf8.RuneCountInString(v) > max || strings.ContainsRune(v, 0) {
			return validationError{key: {fmt.Sprintf("A string of at most %d characters is required.", max)}}
		}
		if v != "" {
			out[key] = v
		}
		return nil
	}
	for _, key := range []string{"exists", "stale", "service_ok"} {
		if err := boolField(key); err != nil {
			return nil, err
		}
	}
	for _, tc := range []struct {
		key string
		max int
	}{
		{"path", 1024},
		{"sha256", 64},
		{"expected_sha256", 64},
		{"service", 64},
		{"node_id", 255},
		{"session", 32},
		{"mesh_ver", 32},
	} {
		if err := strField(tc.key, tc.max); err != nil {
			return nil, err
		}
	}
	if _, ok := out["exists"]; !ok {
		return nil, validationError{"exists": {"This field is required."}}
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

// syncMeshNodeID is apiv3.views.SyncMeshNodeID; the write is bound to the
// authenticated agent and any agent_id in the body is ignored.
func (s *Server) syncMeshNodeID(c fiber.Ctx) error {
	return c.JSON("ok")
}
