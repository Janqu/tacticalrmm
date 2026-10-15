package httpapi

import (
	"context"
	"encoding/json"
	"testing"
)

func TestBackupNativeValidation(t *testing.T) {
	for _, path := range []string{"zfs://tank/../other", "zfs://tank/data@snap", "zfs://tank/data;id", "database://postgresql/user:secret@host/db", "database://unknown/app", "image://windows/../system"} {
		raw, _ := json.Marshal([]string{path})
		if _, problems := backupProfileValues(map[string]json.RawMessage{"paths": raw}, false); len(problems) == 0 {
			t.Fatal("accepted", path)
		}
	}
	paths := json.RawMessage(`["/etc","database://postgresql/app","database://mariadb/app","database://mysql/app","database://mssql/app","image://windows/system","zfs://tank/data"]`)
	if _, problems := backupProfileValues(map[string]json.RawMessage{"paths": paths}, false); len(problems) != 0 {
		t.Fatal(problems)
	}
	if err := (&Server{}).backupRequireNative(context.Background(), "agent", paths); err == nil {
		t.Fatal("unsupported agent accepted")
	}
	if err := (&Server{}).backupRequireNative(context.Background(), "agent", json.RawMessage(`["/etc"]`)); err != nil {
		t.Fatal(err)
	}
	payload := backupJobPayload("https://rmm.example", backupProfile{Paths: paths}, 1)
	if len(payload["paths"].([]string)) != 7 {
		t.Fatal("source selection lost")
	}
}
