package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
)

const snmpProbeMaxBytes = 64 << 20

// Agents fetch the native SNMP probe built by cmd/build-agents
// (qdt-snmp-probe-<platform>-<arch>[.exe]) from SNMP_PROBE_ARTIFACT_DIR,
// preferring the LATEST_AGENT_VER release subdirectory over a flat local build.
func (s *Server) registerSNMPProbeDelivery(app *fiber.App) {
	s.mountSNMPProbeDelivery(app, s.authenticateAgentCallback)
}

func (s *Server) mountSNMPProbeDelivery(app *fiber.App, auth fiber.Handler) {
	// ponytail: process-local limiter; use shared storage only with several API replicas.
	perAgent := limiter.New(limiter.Config{Max: 6, Expiration: time.Hour, KeyGenerator: func(c fiber.Ctx) string {
		return "snmp-probe:" + strconv.FormatInt(c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal).UserID, 10)
	}})
	app.Get("/api/v3/snmp-probe/manifest/", auth, s.snmpProbeManifest)
	app.Get("/api/v3/snmp-probe/download/", auth, perAgent, s.snmpProbeDownload)
}

type snmpProbeArtifact struct {
	size    int64
	modTime time.Time
	sha256  string
	version string
}

// Hashes per path, recomputed when size or mtime change.
var snmpProbeHashes sync.Map

var errSNMPProbeTarget = fiber.NewError(400, "Unsupported platform or architecture.")

// Only fixed names are ever joined to the artifact directory.
func snmpProbeFileName(platform, arch string) (string, error) {
	if platform != "windows" && platform != "linux" && platform != "darwin" && platform != "freebsd" {
		return "", errSNMPProbeTarget
	}
	if arch != "amd64" && arch != "arm64" && (arch != "386" || platform == "freebsd") {
		return "", errSNMPProbeTarget
	}
	name := "qdt-snmp-probe-" + platform + "-" + arch
	if platform == "windows" {
		name += ".exe"
	}
	return name, nil
}

// openSNMPProbe returns the open artifact and its metadata; nil file means unavailable.
func (s *Server) openSNMPProbe(platform, arch string) (*os.File, snmpProbeArtifact, error) {
	name, err := snmpProbeFileName(platform, arch)
	if err != nil || s.SNMPProbeDir == "" {
		return nil, snmpProbeArtifact{}, err
	}
	candidates := []struct{ path, version string }{{filepath.Join(s.SNMPProbeDir, name), ""}}
	if _, ok := agentUpdateVersion(s.LatestAgentVersion); ok {
		candidates = append([]struct{ path, version string }{{filepath.Join(s.SNMPProbeDir, s.LatestAgentVersion, name), s.LatestAgentVersion}}, candidates...)
	}
	for _, candidate := range candidates {
		if info, err := os.Lstat(candidate.path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		file, err := os.Open(candidate.path)
		if err != nil {
			continue
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > snmpProbeMaxBytes {
			file.Close()
			continue
		}
		if cached, ok := snmpProbeHashes.Load(candidate.path); ok {
			artifact := cached.(snmpProbeArtifact)
			if artifact.size == info.Size() && artifact.modTime.Equal(info.ModTime()) {
				return file, artifact, nil
			}
		}
		hash := sha256.New()
		if _, err := io.Copy(hash, file); err != nil {
			file.Close()
			continue
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			file.Close()
			continue
		}
		artifact := snmpProbeArtifact{size: info.Size(), modTime: info.ModTime(), sha256: hex.EncodeToString(hash.Sum(nil)), version: candidate.version}
		if artifact.version == "" {
			artifact.version = "local-" + artifact.sha256[:12]
		}
		snmpProbeHashes.Store(candidate.path, artifact)
		return file, artifact, nil
	}
	return nil, snmpProbeArtifact{}, nil
}

func (s *Server) snmpProbeManifest(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	platform, arch := c.Query("platform"), c.Query("arch")
	file, artifact, err := s.openSNMPProbe(platform, arch)
	if err != nil {
		return err
	}
	if file == nil {
		return c.JSON(fiber.Map{"available": false})
	}
	file.Close()
	return c.JSON(fiber.Map{"available": true, "version": artifact.version, "sha256": artifact.sha256, "size": artifact.size,
		"url": "/api/v3/snmp-probe/download/?platform=" + platform + "&arch=" + arch})
}

func (s *Server) snmpProbeDownload(c fiber.Ctx) error {
	file, artifact, err := s.openSNMPProbe(c.Query("platform"), c.Query("arch"))
	if err != nil {
		return err
	}
	if file == nil {
		return fiber.NewError(404, "SNMP probe is not published for this platform and architecture.")
	}
	c.Set("Cache-Control", "no-store")
	c.Set("Content-Type", "application/octet-stream")
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("X-Content-SHA256", artifact.sha256)
	// SendStream closes the file once the body is written.
	return c.SendStream(file, int(artifact.size))
}
