package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
)

func TestPatchInventoryRequiresAuthentication(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	response, err := app.Test(httptest.NewRequest("GET", "/agents/123456789012345678901/patch-inventory/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal(response.StatusCode)
	}
}

func TestPatchInventoryProjection(t *testing.T) {
	var reply map[string]any
	if err := json.Unmarshal([]byte(`{"agent_id":"device","platform":"linux","supported":true,"scan_complete":true,"checked_at":"2026-10-28T12:00:00Z","package_manager":"apt","packages":[{"name":"libssl","architecture":"amd64","current_version":"1","available_version":"2","needs_update":true,"is_security_update":true}],"repositories":[{"name":"https://user:password@mirror.invalid/repo?token=secret","url":"https://user:password@mirror.invalid/repo?token=secret","enabled":true}]}`), &reply); err != nil {
		t.Fatal(err)
	}
	report, err := decodePatchInventory("device", reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.ScanComplete == nil || !*report.ScanComplete || report.NeedsReboot != nil || report.Packages[0].ID != "libssl:amd64:1:0" || !report.Packages[0].IsSecurityUpdate || report.Repositories[0].URL != "https://mirror.invalid/repo" || report.Repositories[0].Name != "https://mirror.invalid/repo" {
		t.Fatalf("%+v", report)
	}
	delete(reply, "scan_complete")
	report, err = decodePatchInventory("device", reply, nil)
	if err != nil || report.ScanComplete != nil {
		t.Fatalf("legacy quality must remain unknown: %+v %v", report, err)
	}
	reply["scan_complete"] = true
	reply["error"] = "Update metadata could not be read"
	report, err = decodePatchInventory("device", reply, nil)
	if err != nil || report.ScanComplete == nil || *report.ScanComplete {
		t.Fatalf("failed scan must remain incomplete: %+v %v", report, err)
	}
}

func TestPatchInventoryRejectsWrongDeviceAndDuplicatePackages(t *testing.T) {
	reply := map[string]any{"agent_id": "device", "package_manager": "wua", "checked_at": time.Now(), "packages": []any{map[string]any{"id": "guid", "name": "Update"}, map[string]any{"id": "guid", "name": "Update"}}}
	for _, id := range []string{"device", "other"} {
		if _, err := decodePatchInventory(id, reply, nil); err == nil {
			t.Fatal("accepted duplicate or wrong device")
		}
	}
	for _, reply := range []any{nil, "ok", map[string]any{}, map[string]any{"agent_id": "device", "checked_at": time.Now(), "package_manager": "apt", "packages": []any{map[string]any{"name": ""}}}} {
		if _, err := decodePatchInventory("device", reply, nil); err == nil {
			t.Fatal("accepted malformed inventory", reply)
		}
	}
}

func TestPatchInventoryTransportAndTimeout(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{{agentbus.ErrTimeout, 504}, {agentbus.ErrUnavailable, 503}, {errors.New("decode"), 502}} {
		_, err := decodePatchInventory("device", nil, tc.err)
		var httpErr *fiber.Error
		if !errors.As(err, &httpErr) || httpErr.Code != tc.code {
			t.Fatalf("%v", err)
		}
	}
	if got := timeoutForRequest("GET", "/agents/123456789012345678901/patch-inventory/"); got != 130*time.Second {
		t.Fatal(got)
	}
	if got := timeoutForRequest("POST", "/agents/123456789012345678901/patch-inventory/"); got != 30*time.Second {
		t.Fatal(got)
	}
}

func TestSoftwareInventoryAuthenticationAndTimeout(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	response, err := app.Test(httptest.NewRequest("GET", "/agents/123456789012345678901/software-inventory/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal(response.StatusCode)
	}
	if got := timeoutForRequest("GET", "/agents/123456789012345678901/software-inventory/"); got != 130*time.Second {
		t.Fatal(got)
	}
}
func TestSoftwareInventoryPermissionsIndependentFromPatchManagement(t *testing.T) {
	for _, tc := range []struct {
		role accounts.Role
		want int
	}{
		{accounts.Role{}, 403},
		{accounts.Role{CanManageWinupdates: true}, 403},
		{accounts.Role{CanListSoftware: true}, 204},
		{accounts.Role{CanManageSoftware: true}, 403},
	} {
		app := fiber.New()
		app.Use(func(c fiber.Ctx) error { c.Locals("principal", &accounts.Principal{Role: &tc.role}); return c.Next() })
		app.Get("/", requireRead("can_list_software", "can_manage_software"), func(c fiber.Ctx) error { return c.SendStatus(204) })
		response, err := app.Test(httptest.NewRequest("GET", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.want {
			t.Fatalf("%+v: %d", tc, response.StatusCode)
		}
	}
}
func TestInventoryTransactionCapabilities(t *testing.T) {
	for _, tc := range []struct {
		platform, manager, appliance string
		want                         bool
	}{
		{"darwin", "softwareupdate", "", false}, {"darwin", "system_profiler", "", false},
		{"linux", "apt", "", true}, {"linux", "dnf", "", true}, {"linux", "apk", "", false},
		{"linux", "apt", "opnsense", false}, {"windows", "wua", "", true}, {"darwin", "apt", "", false},
	} {
		reply := map[string]any{"agent_id": "device", "checked_at": time.Now(), "platform": tc.platform, "package_manager": tc.manager, "appliance": tc.appliance, "transactions_supported": true}
		report, err := decodePatchInventory("device", reply, nil)
		if err != nil || report.TransactionsSupported != tc.want {
			t.Fatalf("%+v: %+v %v", tc, report, err)
		}
	}
}
