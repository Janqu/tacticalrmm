package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

var setupIDPattern = regexp.MustCompile(`^[a-f0-9]{48}$`)

const maxSetupDevices = 1000

func setupDeviceLimit(requested *int) (int, error) {
	if requested == nil {
		return 1, nil
	}
	if *requested < 1 || *requested > maxSetupDevices {
		return 0, fiber.NewError(400, "Select a device limit of 1 to 1000 for Easy Setup.")
	}
	return *requested, nil
}

func setupIDHash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

func consumeSetupGrant(tx *gorm.DB, hash string, user int64) error {
	result := tx.Exec(`UPDATE qdt_agent_setup SET used_devices=used_devices+1,
 consumed_at=CASE WHEN used_devices+1=max_devices THEN NOW() ELSE NULL END
 WHERE id_hash=? AND user_id=? AND consumed_at IS NULL AND used_devices<max_devices AND expires_at>NOW()`, hash, user)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fiber.NewError(403, "Setup permission expired or device limit reached. Download a new setup.")
	}
	return nil
}

func (s *Server) downloadAgentSetup(c fiber.Ctx, token string, maxDevices int) error {
	if s.WindowsSetupFile == "" || len(s.WindowsSetupSHA256) != 64 {
		return fiber.NewError(503, "Signed Easy Setup is not published yet.")
	}
	file, err := os.Open(s.WindowsSetupFile)
	if err != nil {
		return fiber.NewError(503, "Signed Easy Setup is unavailable.")
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || stat.Size() < 1024 || stat.Size() > 32<<20 {
		return fiber.NewError(503, "Invalid Easy Setup artifact.")
	}
	// Read and hash the same bytes returned to the browser.
	data := make([]byte, stat.Size())
	if _, err := io.ReadFull(file, data); err != nil {
		return fiber.NewError(503, "Could not read Easy Setup artifact.")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != strings.ToLower(s.WindowsSetupSHA256) {
		return fiber.NewError(503, "Easy Setup checksum mismatch.")
	}
	scope, err := verifyInstaller(token, s.Login.SecretKey, time.Now())
	if err != nil {
		return err
	}
	var random [24]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	id := hex.EncodeToString(random[:])
	scope.SetupGrant = setupIDHash(id)
	raw, err := json.Marshal(scope)
	if err != nil {
		return err
	}
	if err := s.DB.WithContext(c.Context()).Exec("INSERT INTO qdt_agent_setup(id_hash,user_id,scope,expires_at,max_devices) VALUES(?,?,?::jsonb,?,?)", scope.SetupGrant, scope.User, string(raw), time.Unix(scope.Expires, 0), maxDevices).Error; err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	c.Set("Content-Type", "application/vnd.microsoft.portable-executable")
	c.Set("Content-Disposition", `attachment; filename="QDT-Setup_`+id+`.exe"`)
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Send(data)
}

func (s *Server) resolveAgentSetup(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	var input struct {
		ID string `json:"id"`
	}
	if len(c.Body()) > 256 || c.Bind().JSON(&input) != nil || !setupIDPattern.MatchString(input.ID) {
		return fiber.NewError(400, "Invalid setup ID. Download a new setup and keep its filename.")
	}
	var row struct{ Scope json.RawMessage }
	hash := setupIDHash(input.ID)
	if err := s.DB.WithContext(c.Context()).Table("qdt_agent_setup").Select("scope").Where("id_hash=? AND consumed_at IS NULL AND used_devices<max_devices AND expires_at>NOW()", hash).Take(&row).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return fiber.NewError(403, "Setup permission expired or device limit reached. Download a new setup.")
		}
		return err
	}
	var scope installerScope
	if json.Unmarshal(row.Scope, &scope) != nil || scope.SetupGrant != hash {
		return fiber.NewError(403, "Invalid setup permission.")
	}
	if deadline := time.Now().Add(10 * time.Minute).Unix(); scope.Expires > deadline {
		scope.Expires = deadline
	}
	token, err := signInstaller(scope, s.Login.SecretKey)
	if err != nil {
		return err
	}
	c.Locals("setupToken", token)
	c.Request().Header.Set("Authorization", "Token "+token)
	return c.Next()
}

func (s *Server) agentSetupInfo(c fiber.Ctx) error {
	scope := c.Locals("installerScope").(*installerScope)
	if err := hasPermOnObject(s.DB.WithContext(c.Context()), c, true, scope.Site); err != nil {
		return err
	}
	api, err := installerURL(s.AgentAPIURL)
	if err != nil {
		return err
	}
	base, err := installerURL(s.AgentArtifactBaseURL)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(api, "https://") || !strings.HasPrefix(base, "https://") {
		return fiber.NewError(503, "Easy Setup requires HTTPS.")
	}
	hashes, err := loadAgentUpdateManifest(c.Context(), base, s.LatestAgentVersion)
	if err != nil {
		return fiber.NewError(503, "Agent manifest unavailable.")
	}
	name, err := publishedAgentArtifact(hashes, s.LatestAgentVersion, "windows", "amd64", true)
	if err != nil {
		return fiber.NewError(503, "Windows agent unavailable.")
	}
	return c.JSON(fiber.Map{"api": api, "token": c.Locals("setupToken"), "url": base + "/" + name, "sha256": hashes[name]})
}
