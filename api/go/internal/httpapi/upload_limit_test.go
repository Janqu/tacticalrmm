package httpapi

import "testing"

func TestInventoryLargeUploadLimit(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"POST", "/qdt_inventory/assets/1/attachments/", true},
		{"PUT", "/qdt_inventory/assets/1/attachments/", false},
		{"POST", "/qdt_inventory/assets//attachments/", false},
		{"POST", "/qdt_inventory/assets/1/attachments/2/", false},
		{"POST", "/qdt_inventory/assets/1/../attachments/", false},
		{"POST", "/api/v3/checkrunner/", false},
		{"POST", "/qdt_inventory/plans/7/backgrounds/", true},
		{"GET", "/qdt_inventory/plans/7/backgrounds/", false},
		{"POST", "/qdt_inventory/plans//backgrounds/", false},
		{"POST", "/qdt_inventory/plans/7/backgrounds/3/", false},
		{"POST", "/qdt_inventory/plans/7/attachments/", false},
		{"POST", "/qdt_inventory/assets/7/backgrounds/", false},
		{"POST", "/qdt_inventory/extract-nameplate/", true},
		{"PUT", "/qdt_inventory/extract-nameplate/", false},
		{"POST", "/qdt_inventory/extract-nameplate/extra/", false},
	} {
		if inventoryLargeUpload(tc.method, tc.path) != tc.allowed {
			t.Fatalf("%s %s", tc.method, tc.path)
		}
	}
}

func TestBackupLargeUploadLimit(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"PUT", "/qdt_backup/agent/blobs/01234567-89ab-cdef-0123-456789abcdef/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef/", true},
		{"PUT", "/qdt_backup/agent/runs/1/manifest/", true},
		{"POST", "/qdt_backup/agent/blobs/01234567-89ab-cdef-0123-456789abcdef/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef/", false},
		{"PUT", "/qdt_backup/profiles/", false},
	} {
		if backupLargeUpload(tc.method, tc.path) != tc.allowed {
			t.Fatalf("%s %s", tc.method, tc.path)
		}
	}
}

func TestPortalPhotoLargeUploadLimit(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"POST", "/service_desk/portal/floorplans/3/devices/9/photos/", true},
		{"PUT", "/service_desk/portal/floorplans/3/devices/9/photos/", false},
		{"POST", "/service_desk/portal/floorplans/3/devices/9/photos/1/", false},
		{"POST", "/service_desk/portal/floorplans//devices/9/photos/", false},
		{"POST", "/service_desk/portal/floorplans/3/devices//photos/", false},
		{"POST", "/service_desk/portal/floorplans/3/devices/9/../photos/", false},
		{"POST", "/service_desk/portal/floorplans/3/x/devices/9/photos/", false},
		{"POST", "/service_desk/portal/floorplans/3/", false},
		{"POST", "/service_desk/portal/tickets/3/devices/9/photos/", false},
	} {
		if largeUpload(tc.method, tc.path) != tc.allowed {
			t.Fatalf("%s %s", tc.method, tc.path)
		}
	}
}

// TestLargeUploadUnion pins that largeUpload admits every allowlist from both
// the deploy line and feat/portal-users after their merge.
func TestLargeUploadUnion(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"POST", "/qdt_inventory/assets/1/attachments/", true},
		{"PUT", "/qdt_backup/agent/runs/1/manifest/", true},
		{"POST", "/service_desk/portal/tickets/5/attachments/", true},
		{"POST", "/service_desk/tickets/5/attachments/", true},
		{"POST", "/service_desk/portal/floorplans/3/devices/9/photos/", true},
		{"PUT", "/service_desk/avatars/me/", true},
		{"PUT", "/service_desk/portal/avatar/", true},
		{"PUT", "/service_desk/avatars/contacts/12/", true},
		{"PUT", "/service_desk/articles/4/videos/7/parts/1/", true},
		{"POST", "/reporting/assets/upload/", true},
		{"POST", "/mcp", true},
		{"POST", "/mcp/", true},
		{"GET", "/mcp", false},
		{"POST", "/service_desk/avatars/me/", false},
		{"POST", "/service_desk/tickets/x/attachments/", false},
		{"POST", "/api/v3/checkrunner/", false},
	} {
		if largeUpload(tc.method, tc.path) != tc.allowed {
			t.Errorf("%s %s", tc.method, tc.path)
		}
	}
}
