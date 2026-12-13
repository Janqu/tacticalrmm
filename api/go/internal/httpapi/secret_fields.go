package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Database secrets sealed with the attachment keyring (QDT_ATTACHMENT_KEY), see
// attachcrypt.SealField and migration 151. Reads accept legacy plaintext until
// SealLegacySecrets has converted it; writes always seal and fail without a keyring.

// ponytail: one keyring per process, set by New and the job commands; pass it per Server
// if a process ever has to serve two keyrings.
var secretKeys atomic.Pointer[attachcrypt.Keyring]

// UseSecretKeyring sets the keyring for sealed database fields. nil means no key:
// sealed values cannot be read and secret writes are refused.
func UseSecretKeyring(keys *attachcrypt.Keyring) { secretKeys.Store(keys) }

type sealedColumn struct{ table, column string }

// sealedColumns lists every column stored with SealField. qdt_rustdesk_oidc.signing_key is bytea.
var sealedColumns = []sealedColumn{
	{"core_coresettings", "open_ai_token"}, {"core_coresettings", "minimax_token"}, {"core_coresettings", "hetzner_token"},
	{"core_coresettings", "twilio_auth_token"}, {"core_coresettings", "smtp_host_password"},
	{"accounts_user", "totp_key"},
	{"qdt_snmp_snmpdevice", "community"},
	{"qdt_rustdesk_oidc", "signing_key"},
}

var coreSealedFields = []string{"open_ai_token", "minimax_token", "hetzner_token", "twilio_auth_token", "smtp_host_password"}

func secretError(err error) error {
	if errors.Is(err, attachcrypt.ErrNoKeyring) {
		return fiber.NewError(503, "Gespeicherte Geheimnisse sind verschlüsselt, aber QDT_ATTACHMENT_KEY ist nicht konfiguriert.")
	}
	return err
}

func openSecret(table string, id int64, column, value string) (string, error) {
	plain, err := secretKeys.Load().OpenField(value, attachcrypt.FieldContext(table, id, column))
	return plain, secretError(err)
}

func sealSecret(table string, id int64, column, value string) (string, error) {
	sealed, err := secretKeys.Load().SealField(value, attachcrypt.FieldContext(table, id, column))
	return sealed, secretError(err)
}

// openCoreSecrets decrypts the secret columns of a core_coresettings row map in place.
func openCoreSecrets(row map[string]any) error {
	id := int64(checkResultInt(row["id"]))
	for _, field := range coreSealedFields {
		if text, ok := row[field].(string); ok {
			plain, err := openSecret(coreSettingsTable, id, field, text)
			if err != nil {
				return err
			}
			row[field] = plain
		}
	}
	return nil
}

// sealCoreSecrets seals the secret columns of a core_coresettings update map in place.
func sealCoreSecrets(id int64, set map[string]any) error {
	for _, field := range coreSealedFields {
		if text, ok := set[field].(string); ok {
			sealed, err := sealSecret(coreSettingsTable, id, field, text)
			if err != nil {
				return err
			}
			set[field] = sealed
		}
	}
	return nil
}

// SealLegacySecrets seals plaintext values left from before migration 151. It runs at API
// start under an advisory lock, so parallel starts do not race, and each row is replaced
// inside one transaction that holds row locks. Without a keyring it changes nothing.
func SealLegacySecrets(ctx context.Context, db *gorm.DB, logger *slog.Logger) (int, error) {
	keys := secretKeys.Load()
	if keys == nil {
		logger.Warn("QDT_ATTACHMENT_KEY is not set: database secrets (SMTP, Twilio, AI tokens, TOTP keys, SNMP communities, RustDesk OIDC key) stay plaintext and cannot be changed")
		return 0, nil
	}
	var narrow int64
	if err := db.WithContext(ctx).Raw(`SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND character_maximum_length IS NOT NULL
 AND (table_name, column_name) IN (('core_coresettings','open_ai_token'),('core_coresettings','minimax_token'),('core_coresettings','hetzner_token'),
 ('core_coresettings','twilio_auth_token'),('core_coresettings','smtp_host_password'),('accounts_user','totp_key'),('qdt_snmp_snmpdevice','community'))`).Scan(&narrow).Error; err != nil {
		return 0, err
	}
	if narrow > 0 {
		return 0, errors.New("migration 151_sealed_secrets.sql is not applied; secrets stay plaintext")
	}
	sealed := 0
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(1363432533, 151)").Error; err != nil {
			return err
		}
		for _, target := range sealedColumns {
			if target.table == "qdt_rustdesk_oidc" {
				if exists, err := tableExists(tx, target.table); err != nil || !exists {
					continue
				}
			}
			var rows []struct {
				ID    int64
				Value []byte
			}
			query := fmt.Sprintf("SELECT id, %s AS value FROM %s WHERE %s IS NOT NULL FOR UPDATE", target.column, target.table, target.column)
			if err := tx.Raw(query).Scan(&rows).Error; err != nil {
				return err
			}
			for _, row := range rows {
				if len(row.Value) == 0 || attachcrypt.IsSealedField(string(row.Value)) {
					continue
				}
				text, err := keys.SealField(string(row.Value), attachcrypt.FieldContext(target.table, row.ID, target.column))
				if err != nil {
					return err
				}
				var value any = text
				if target.table == "qdt_rustdesk_oidc" {
					value = []byte(text)
				}
				if err := tx.Exec(fmt.Sprintf("UPDATE %s SET %s=? WHERE id=?", target.table, target.column), value, row.ID).Error; err != nil {
					return err
				}
				sealed++
			}
		}
		return nil
	})
	return sealed, err
}

func tableExists(tx *gorm.DB, table string) (bool, error) {
	var exists bool
	err := tx.Raw("SELECT to_regclass(?) IS NOT NULL", table).Scan(&exists).Error
	return exists, err
}

// openSecretBytes is openSecret for bytea columns (legacy values are raw bytes).
func openSecretBytes(table string, id int64, column string, value []byte) ([]byte, error) {
	if !strings.HasPrefix(string(value), attachcrypt.FieldPrefix) {
		return value, nil
	}
	plain, err := openSecret(table, id, column, string(value))
	return []byte(plain), err
}

// totpSecret returns the user's TOTP key in plaintext ("" if none).
func totpSecret(user accounts.User) (string, error) {
	if user.TOTPKey == nil {
		return "", nil
	}
	return openSecret("accounts_user", user.ID, "totp_key", *user.TOTPKey)
}

// LoadSecretKeyring reads QDT_ATTACHMENT_KEY for commands that build a Server without New.
func LoadSecretKeyring(getenv func(string) string) error {
	keys, err := attachcrypt.FromEnv(getenv)
	if err != nil {
		return errors.New("QDT_ATTACHMENT_KEY: " + err.Error())
	}
	UseSecretKeyring(keys)
	return nil
}
