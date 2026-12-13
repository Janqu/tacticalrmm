package attachcrypt

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestFieldSealOpen(t *testing.T) {
	keys, err := NewKeyring(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ctx := FieldContext("core_coresettings", 1, "smtp_host_password")
	sealed, err := keys.SealField("hunter2", ctx)
	if err != nil || !IsSealedField(sealed) || strings.Contains(sealed, "hunter2") {
		t.Fatalf("sealed %q, %v", sealed, err)
	}
	if plain, err := keys.OpenField(sealed, ctx); err != nil || plain != "hunter2" {
		t.Fatalf("open %q, %v", plain, err)
	}
	// Bound to row and column.
	if _, err := keys.OpenField(sealed, FieldContext("core_coresettings", 2, "smtp_host_password")); !errors.Is(err, ErrAuth) {
		t.Fatalf("other row opened: %v", err)
	}
	if _, err := keys.OpenField(sealed[:len(sealed)-2]+"AA", ctx); err == nil {
		t.Fatal("tampered value opened")
	}
	// Legacy plaintext and empty values pass through.
	if plain, err := keys.OpenField("legacy", ctx); err != nil || plain != "legacy" {
		t.Fatalf("legacy %q, %v", plain, err)
	}
	if v, err := keys.SealField("", ctx); err != nil || v != "" {
		t.Fatalf("empty %q, %v", v, err)
	}
	// Without a keyring: no plaintext writes, no reads of sealed values.
	var none *Keyring
	if _, err := none.SealField("x", ctx); !errors.Is(err, ErrNoKeyring) {
		t.Fatalf("nil keyring sealed: %v", err)
	}
	if _, err := none.OpenField(sealed, ctx); !errors.Is(err, ErrNoKeyring) {
		t.Fatalf("nil keyring opened: %v", err)
	}
	if plain, err := none.OpenField("legacy", ctx); err != nil || plain != "legacy" {
		t.Fatalf("nil keyring legacy %q, %v", plain, err)
	}
	// Retired keys still open old values.
	rotated, _ := NewKeyring(bytes.Repeat([]byte{8}, 32), bytes.Repeat([]byte{7}, 32))
	if plain, err := rotated.OpenField(sealed, ctx); err != nil || plain != "hunter2" {
		t.Fatalf("rotated %q, %v", plain, err)
	}
}
