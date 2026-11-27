package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestSetupGrantPostgres(t *testing.T) {
	for _, maxDevices := range []int{1, 3, 5} {
		t.Run(fmt.Sprint(maxDevices), func(t *testing.T) { testSetupGrant(t, maxDevices) })
	}
}

func testSetupGrant(t *testing.T, maxDevices int) {
	tx := wolTestDB(t)
	if err := tx.AutoMigrate(&accounts.User{}); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/047_agent_setup.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	migration, err = os.ReadFile("../../migrations/050_agent_setup_devices.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	user := accounts.User{ID: 9, Username: "setup-test", IsActive: true}
	if err := tx.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	data := []byte(strings.Repeat("signed-fixture", 100))
	sum := sha256.Sum256(data)
	path := filepath.Join(t.TempDir(), "setup.exe")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx, WindowsSetupFile: path, WindowsSetupSHA256: hex.EncodeToString(sum[:])}
	s.Login.SecretKey = strings.Repeat("s", 32)
	scope := installerScope{User: 9, Site: 11, MonitoringType: "server", Expires: time.Now().Add(maxInstallerHours * time.Hour).Unix()}
	token, err := signInstaller(scope, s.Login.SecretKey)
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/download", func(c fiber.Ctx) error { return s.downloadAgentSetup(c, token, maxDevices) })
	app.Post("/resolve", s.resolveAgentSetup, s.authenticateEnrollment, func(c fiber.Ctx) error { return c.JSON(fiber.Map{"token": c.Locals("setupToken")}) })
	response, err := app.Test(httptest.NewRequest("POST", "/download", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 || string(body) != string(data) {
		t.Fatal("signed binary changed", response.StatusCode)
	}
	match := regexp.MustCompile(`QDT-Setup_([a-f0-9]{48})\.exe`).FindStringSubmatch(response.Header.Get("Content-Disposition"))
	if match == nil {
		t.Fatal("missing filename")
	}
	id := match[1]
	resolve := func(want int) {
		t.Helper()
		request := httptest.NewRequest("POST", "/resolve", strings.NewReader(`{"id":"`+id+`"}`))
		request.Header.Set("Content-Type", "application/json")
		res, err := app.Test(request)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("resolve got %d want %d", res.StatusCode, want)
		}
		if want == 200 {
			var result map[string]string
			json.NewDecoder(res.Body).Decode(&result)
			got, err := verifyInstaller(result["token"], s.Login.SecretKey, time.Now())
			if err != nil || got.SetupGrant != setupIDHash(id) || got.Expires > time.Now().Add(10*time.Minute).Unix() {
				t.Fatal("invalid short-lived enrollment token")
			}
		}
	}
	resolve(200)
	if err := tx.Model(&accounts.User{}).Where("id=9").Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	resolve(401)
	tx.Model(&accounts.User{}).Where("id=9").Update("is_active", true)
	tx.SavePoint("before_enrollment")
	if err := consumeSetupGrant(tx, setupIDHash(id), 10); err == nil {
		t.Fatal("wrong user consumed a device slot")
	}
	for used := 1; used <= maxDevices; used++ {
		if err := consumeSetupGrant(tx, setupIDHash(id), 9); err != nil {
			t.Fatal(err)
		}
		if used < maxDevices {
			resolve(200)
		}
	}
	if err := consumeSetupGrant(tx, setupIDHash(id), 9); err == nil {
		t.Fatal("grant reused")
	}
	resolve(403)
	tx.RollbackTo("before_enrollment")
	resolve(200)
	var remaining int
	if err := tx.Raw("SELECT max_devices-used_devices FROM qdt_agent_setup WHERE id_hash=?", setupIDHash(id)).Scan(&remaining).Error; err != nil || remaining != maxDevices {
		t.Fatal("failed enrollment consumed a device slot", remaining, err)
	}
	if maxDevices > 1 {
		if err := consumeSetupGrant(tx, setupIDHash(id), 9); err != nil {
			t.Fatal(err)
		}
		remaining--
	}
	if err := tx.Exec("UPDATE qdt_agent_setup SET expires_at=NOW()-interval '1 second'").Error; err != nil {
		t.Fatal(err)
	}
	resolve(403)
	if err := consumeSetupGrant(tx, setupIDHash(id), 9); err == nil {
		t.Fatal("expired grant consumed a device slot")
	}
	var afterExpiry int
	if err := tx.Raw("SELECT max_devices-used_devices FROM qdt_agent_setup WHERE id_hash=?", setupIDHash(id)).Scan(&afterExpiry).Error; err != nil || afterExpiry != remaining {
		t.Fatal("expiry changed remaining device slots", afterExpiry, err)
	}
	s.WindowsSetupSHA256 = strings.Repeat("0", 64)
	res, err := app.Test(httptest.NewRequest("POST", "/download", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 503 {
		t.Fatal("served altered setup")
	}
}

func TestSetupDeviceLimit(t *testing.T) {
	if got, err := setupDeviceLimit(nil); err != nil || got != 1 {
		t.Fatal("legacy callers must get a single-device setup", got, err)
	}
	for _, requested := range []int{-1, 0, 1, 20, maxSetupDevices, maxSetupDevices + 1} {
		got, err := setupDeviceLimit(&requested)
		valid := requested >= 1 && requested <= maxSetupDevices
		if (err == nil) != valid || valid && got != requested {
			t.Fatalf("device limit %d: %d, %v", requested, got, err)
		}
	}
}

func TestInstallerRejectsInvalidDeviceLimits(t *testing.T) {
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 9, IsSuperuser: true}})
		return c.Next()
	}, s.agentInstaller)
	for _, options := range []struct{ method, limit string }{
		{"exe", "0"}, {"exe", "-1"}, {"exe", "1001"}, {"exe", "1.5"}, {"exe", `"20"`}, {"powershell", "20"},
	} {
		body := fmt.Sprintf(`{"installMethod":%q,"site":11,"client":1,"expires":8,"agenttype":"workstation","plat":"windows","goarch":"amd64","max_devices":%s}`, options.method, options.limit)
		request := httptest.NewRequest("POST", "/", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response, err := app.Test(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 400 {
			t.Fatalf("invalid options %s: %d", body, response.StatusCode)
		}
	}
}
