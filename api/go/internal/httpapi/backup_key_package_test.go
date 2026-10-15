package httpapi

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/scrypt"
)

func testBackupKeyPackage(t *testing.T, repo uuid.UUID, password string, key []byte) string {
	t.Helper()
	p := backupRecoveryPackage{Version: 1, RepoID: repo.String(), Salt: make([]byte, 32)}
	if _, err := rand.Read(p.Salt); err != nil {
		t.Fatal(err)
	}
	wrapper, err := scrypt.Key([]byte(password), p.Salt, 32768, 8, 1, 32)
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := chacha20poly1305.NewX(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	p.Sealed = cipher.Seal(nonce, nonce, key, []byte("qdt-backup-key-v1:"+repo.String()))
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBackupPasswordChangePreservesOldBackups(t *testing.T) {
	repo := uuid.New()
	key := bytes.Repeat([]byte{7}, 32)
	oldPassword, newPassword := "old-test-password", "new-test-password"
	original := testBackupKeyPackage(t, repo, oldPassword, key)
	changed, err := backupChangeKeyPassword(original, oldPassword, newPassword, repo)
	if err != nil {
		t.Fatal(err)
	}
	if original == changed {
		t.Fatal("package did not change")
	}
	var p backupRecoveryPackage
	if err := json.Unmarshal([]byte(changed), &p); err != nil {
		t.Fatal(err)
	}
	wrapper, _ := scrypt.Key([]byte(newPassword), p.Salt, 32768, 8, 1, 32)
	cipher, _ := chacha20poly1305.NewX(wrapper)
	restored, err := cipher.Open(nil, p.Sealed[:24], p.Sealed[24:], []byte("qdt-backup-key-v1:"+repo.String()))
	if err != nil || !bytes.Equal(key, restored) {
		t.Fatal("data key rotated; old backups would become unreadable", err)
	}
	if _, err := backupChangeKeyPassword(changed, oldPassword, newPassword, repo); err == nil {
		t.Fatal("old password unlocks new package")
	}
	// Existing offline copies deliberately remain usable with their original password.
	if _, err := backupChangeKeyPassword(original, oldPassword, newPassword, repo); err != nil {
		t.Fatal("old exported package invalidated", err)
	}
	for _, tc := range []struct {
		data, password string
		repo           uuid.UUID
	}{
		{original, "wrong-password", repo}, {original, oldPassword, uuid.New()}, {"{}", oldPassword, repo},
	} {
		if _, err := backupChangeKeyPassword(tc.data, tc.password, newPassword, tc.repo); err == nil {
			t.Fatal("invalid package/password accepted")
		}
	}
}
