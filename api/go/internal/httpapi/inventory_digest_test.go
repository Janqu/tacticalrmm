package httpapi

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/database"
	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
)

// The contract harness supplies an isolated Django schema and six due entries.
func TestInventoryDigestCompletion(t *testing.T) {
	dsn := os.Getenv("TRMM_INVENTORY_DIGEST_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated inventory fixture required")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var schema string
	if err := db.Raw("SELECT current_schema()").Scan(&schema).Error; err != nil || !strings.HasPrefix(schema, "go_contract_") {
		t.Fatal("isolated contract schema required")
	}
	s := &Server{DB: db}
	now := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	exec := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	stats, err := s.sendInventoryDigest(ctx, now, false, func(context.Context, mailer.Settings, mailer.Message) error {
		calls++
		var claimed int64
		if err := db.Table("qdt_inventory_digest_claim").Where("state='sending'").Count(&claimed).Error; err != nil || claimed != 6 {
			t.Fatalf("uncommitted claims: %d %v", claimed, err)
		}
		exec("UPDATE qdt_inventory_asset SET warranty_until='2026-09-23' WHERE id=51")
		// A newer invocation can finish while the older SMTP send is still pending.
		newer, err := s.sendInventoryDigest(ctx, now.Add(time.Second), false, func(context.Context, mailer.Settings, mailer.Message) error { calls++; return nil })
		if err != nil || !newer.Sent || newer.Entries != 1 {
			t.Fatalf("new date: %+v %v", newer, err)
		}
		return nil
	})
	if err != nil || !stats.Sent || calls != 2 {
		t.Fatalf("%+v %v calls=%d", stats, err, calls)
	}
	var marker string
	if err := db.Raw("SELECT warranty_notified_for::text FROM qdt_inventory_asset WHERE id=51").Scan(&marker).Error; err != nil || marker != "2026-09-23" {
		t.Fatalf("stale completion: %s %v", marker, err)
	}
	exec("UPDATE qdt_inventory_asset SET warranty_until='2026-09-22' WHERE id=51")
	stats, err = s.sendInventoryDigest(ctx, now, false, func(context.Context, mailer.Settings, mailer.Message) error {
		calls++
		exec("ALTER TABLE qdt_inventory_digest_claim ADD CONSTRAINT reject_completion CHECK (state <> 'sent') NOT VALID")
		return nil
	})
	exec("ALTER TABLE qdt_inventory_digest_claim DROP CONSTRAINT reject_completion")
	if err == nil || !stats.Sent {
		t.Fatalf("completion failure concealed: %+v %v", stats, err)
	}
	stats, err = s.sendInventoryDigest(ctx, now, false, func(context.Context, mailer.Settings, mailer.Message) error { calls++; return nil })
	if err != nil || stats.Entries != 0 || calls != 3 {
		t.Fatalf("accepted mail replayed: %+v %v calls=%d", stats, err, calls)
	}
}
