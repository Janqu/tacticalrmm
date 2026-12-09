package httpapi

import "strings"

func largeUpload(method, path string) bool {
	return inventoryLargeUpload(method, path) || backupLargeUpload(method, path) || portalPhotoLargeUpload(method, path) || avatarLargeUpload(method, path) ||
		method == "POST" && path == "/reporting/assets/upload/"
}

func inventoryLargeUpload(method, path string) bool {
	if method == "POST" && path == "/qdt_inventory/extract-nameplate/" {
		return true
	}
	if method != "POST" {
		return false
	}
	// Asset attachments and floorplan background previews both accept up to 10 MiB.
	id, ok := strings.CutPrefix(path, "/qdt_inventory/assets/")
	if ok {
		id, ok = strings.CutSuffix(id, "/attachments/")
	} else if id, ok = strings.CutPrefix(path, "/qdt_inventory/plans/"); ok {
		id, ok = strings.CutSuffix(id, "/backgrounds/")
	}
	if !ok || id == "" {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// portalPhotoLargeUpload admits POST /service_desk/portal/floorplans/<id>/devices/<id>/photos/.
func portalPhotoLargeUpload(method, path string) bool {
	rest, ok := strings.CutPrefix(path, "/service_desk/portal/floorplans/")
	if method != "POST" || !ok {
		return false
	}
	plan, rest, ok := strings.Cut(rest, "/devices/")
	asset, ok2 := strings.CutSuffix(rest, "/photos/")
	return ok && ok2 && digits(plan) && digits(asset)
}

func digits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

func backupLargeUpload(method, path string) bool {
	return method == "PUT" && (strings.HasPrefix(path, "/qdt_backup/agent/blobs/") || strings.HasPrefix(path, "/qdt_backup/agent/runs/"))
}
