package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/gofiber/fiber/v3"
)

func testSecretKeys(t *testing.T) *attachcrypt.Keyring {
	t.Helper()
	keys, err := attachcrypt.NewKeyring(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	previous := secretKeys.Load()
	t.Cleanup(func() { UseSecretKeyring(previous) })
	UseSecretKeyring(keys)
	return keys
}

func TestCoreSecretsRoundTrip(t *testing.T) {
	testSecretKeys(t)
	set := map[string]any{"smtp_host_password": "pw", "open_ai_token": "", "default_time_zone": "Europe/Berlin"}
	if err := sealCoreSecrets(1, set); err != nil {
		t.Fatal(err)
	}
	if !attachcrypt.IsSealedField(set["smtp_host_password"].(string)) || set["open_ai_token"] != "" || set["default_time_zone"] != "Europe/Berlin" {
		t.Fatalf("unexpected seal result %v", set)
	}
	row := map[string]any{"id": int64(1), "smtp_host_password": set["smtp_host_password"], "twilio_auth_token": "legacy"}
	if err := openCoreSecrets(row); err != nil || row["smtp_host_password"] != "pw" || row["twilio_auth_token"] != "legacy" {
		t.Fatalf("open %v %v", row, err)
	}
	// Sealed to row 1: row 2 must not open it.
	if err := openCoreSecrets(map[string]any{"id": int64(2), "smtp_host_password": set["smtp_host_password"]}); err == nil {
		t.Fatal("secret opened under another row id")
	}
	totp, _ := sealSecret("accounts_user", 7, "totp_key", "JBSWY3DPEHPK3PXP")
	if plain, err := totpSecret(accounts.User{ID: 7, TOTPKey: &totp}); err != nil || plain != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("totp %q %v", plain, err)
	}
	UseSecretKeyring(nil)
	var fe *fiber.Error
	if _, err := sealSecret("accounts_user", 7, "totp_key", "x"); !errors.As(err, &fe) || fe.Code != 503 {
		t.Fatalf("plaintext write without keyring: %v", err)
	}
	if _, err := totpSecret(accounts.User{ID: 7, TOTPKey: &totp}); !errors.As(err, &fe) || fe.Code != 503 {
		t.Fatalf("sealed read without keyring: %v", err)
	}
}

func TestOpenProbeCommunities(t *testing.T) {
	testSecretKeys(t)
	sealed, _ := sealSecret("qdt_snmp_snmpdevice", 4, "community", "s3cret")
	raw := []byte(`[{"id":4,"community":"` + sealed + `","metric_map":{"a":1}},{"id":5,"community":"public","metric_map":{}}]`)
	out, err := openProbeCommunities(raw)
	if err != nil || !strings.Contains(string(out), `"community":"s3cret"`) || !strings.Contains(string(out), `"community":"public"`) || strings.Contains(string(out), "qdtsec1") {
		t.Fatalf("%s %v", out, err)
	}
	if out, err := openProbeCommunities([]byte(`[]`)); err != nil || string(out) != "[]" {
		t.Fatalf("empty list %s %v", out, err)
	}
}

// PostgreSQL: SealLegacySecrets converts plaintext in place, is idempotent, and readers
// see plaintext afterwards. Temporary tables in a rolled-back transaction.
func TestSealLegacySecretsPostgres(t *testing.T) {
	dsn := os.Getenv("SECRET_FIELDS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set SECRET_FIELDS_TEST_DATABASE_URL for PostgreSQL integration")
	}
	keys := testSecretKeys(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal("test database unavailable")
	}
	pool, _ := db.DB()
	defer pool.Close()
	tx := db.WithContext(ctx).Begin()
	defer tx.Rollback()
	if err := tx.Exec(`CREATE TEMP TABLE core_coresettings (id integer PRIMARY KEY, open_ai_token text, minimax_token text, hetzner_token text, twilio_auth_token text, smtp_host_password text NOT NULL);
 CREATE TEMP TABLE accounts_user (id integer PRIMARY KEY, totp_key text);
 CREATE TEMP TABLE qdt_snmp_snmpdevice (id integer PRIMARY KEY, community text NOT NULL);
 CREATE TEMP TABLE qdt_rustdesk_oidc (id integer PRIMARY KEY, signing_key bytea NOT NULL);
 INSERT INTO core_coresettings VALUES (1,'sk-open',NULL,'','tw','smtp-pw');
 INSERT INTO accounts_user VALUES (1,'JBSWY3DPEHPK3PXP'),(2,NULL),(3,'');
 INSERT INTO qdt_snmp_snmpdevice VALUES (9,'public');
 INSERT INTO qdt_rustdesk_oidc VALUES (1,'\x0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20'::bytea);`).Error; err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	n, err := SealLegacySecrets(ctx, tx, logger)
	if err != nil || n != 6 {
		t.Fatalf("sealed %d, %v", n, err)
	}
	if n, err := SealLegacySecrets(ctx, tx, logger); err != nil || n != 0 {
		t.Fatalf("second run sealed %d, %v", n, err)
	}
	var stored struct{ OpenAIToken, SMTPHostPassword, HetznerToken string }
	tx.Raw("SELECT open_ai_token, smtp_host_password, hetzner_token FROM core_coresettings").Scan(&stored)
	if !attachcrypt.IsSealedField(stored.OpenAIToken) || !attachcrypt.IsSealedField(stored.SMTPHostPassword) || stored.HetznerToken != "" {
		t.Fatalf("core not sealed: %+v", stored)
	}
	core := map[string]any{"id": int64(1), "open_ai_token": stored.OpenAIToken, "smtp_host_password": stored.SMTPHostPassword}
	if err := openCoreSecrets(core); err != nil || core["open_ai_token"] != "sk-open" || core["smtp_host_password"] != "smtp-pw" {
		t.Fatalf("core open %v %v", core, err)
	}
	var community string
	tx.Raw("SELECT community FROM qdt_snmp_snmpdevice WHERE id=9").Scan(&community)
	if plain, err := keys.OpenField(community, attachcrypt.FieldContext("qdt_snmp_snmpdevice", 9, "community")); err != nil || plain != "public" {
		t.Fatalf("community %q %v", plain, err)
	}
	s := &Server{}
	cfg, err := s.loadRustDeskOIDC(tx)
	if err != nil || cfg == nil || len(cfg.SigningKey) != 32 || cfg.SigningKey[0] != 1 || cfg.SigningKey[31] != 0x20 {
		t.Fatalf("rustdesk key %v %v", cfg, err)
	}
}
