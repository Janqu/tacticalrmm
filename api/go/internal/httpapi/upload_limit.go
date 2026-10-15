package httpapi

import "strings"

func largeUpload(method, path string) bool {
	return inventoryLargeUpload(method, path) || backupLargeUpload(method, path) ||
		method == "POST" && path == "/reporting/assets/upload/"
}

func inventoryLargeUpload(method, path string) bool {
	if method == "POST" && path == "/qdt_inventory/extract-nameplate/" {
		return true
	}
	if method != "POST" || !strings.HasPrefix(path, "/qdt_inventory/assets/") || !strings.HasSuffix(path, "/attachments/") {
		return false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/qdt_inventory/assets/"), "/attachments/")
	if id == "" {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func backupLargeUpload(method, path string) bool {
	return method == "PUT" && (strings.HasPrefix(path, "/qdt_backup/agent/blobs/") || strings.HasPrefix(path, "/qdt_backup/agent/runs/"))
}
