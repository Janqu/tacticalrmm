package httpapi

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServicePortalConfiguration(t *testing.T) {
	t.Setenv("SERVICE_DESK_SETTINGS_DIR", "")
	for _, name := range []string{"SERVICE_DESK_PORTAL_URL", "SERVICE_DESK_M365_MAILBOX", "SERVICE_DESK_M365_TENANT_ID", "SERVICE_DESK_M365_CLIENT_ID", "SERVICE_DESK_M365_CLIENT_SECRET_FILE"} {
		t.Setenv(name, "")
	}
	config, err := LoadServiceDeskConfig()
	if err != nil || config.Graph != nil || config.PortalURL != "" {
		t.Fatal("disabled default changed")
	}
	for _, origin := range []string{"http://portal.example.test", "https://user@portal.example.test", "https://portal.example.test/path", "https://portal.example.test/?redirect=evil", "https://portal.example.test/#fragment"} {
		t.Setenv("SERVICE_DESK_PORTAL_URL", origin)
		if _, err := LoadServiceDeskConfig(); err == nil {
			t.Fatalf("invalid portal origin accepted: %s", origin)
		}
	}
	t.Setenv("SERVICE_DESK_PORTAL_URL", "https://portal.q-dt.de/")
	t.Setenv("SERVICE_DESK_M365_MAILBOX", "support@example.test")
	if _, err := LoadServiceDeskConfig(); err == nil {
		t.Fatal("partial mailbox configuration accepted")
	}
	t.Setenv("SERVICE_DESK_M365_TENANT_ID", "tenant")
	t.Setenv("SERVICE_DESK_M365_CLIENT_ID", "client")
	file := filepath.Join(t.TempDir(), "credential")
	if err := os.WriteFile(file, []byte("test-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SERVICE_DESK_M365_CLIENT_SECRET_FILE", file)
	config, err = LoadServiceDeskConfig()
	if err != nil || config.Graph == nil || config.PortalURL != "https://portal.q-dt.de" {
		t.Fatal("complete config rejected")
	}
}
