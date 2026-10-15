package httpapi

import (
	"crypto/rand"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/scrypt"
)

// Version 1 is the existing agent recovery-file format. Changing its password
// wraps the same 32-byte repository key; it never rotates the data key.
type backupRecoveryPackage struct {
	Version int    `json:"version"`
	RepoID  string `json:"repo_id"`
	Salt    []byte `json:"salt"`
	Sealed  []byte `json:"sealed"`
}

func backupChangeKeyPassword(encoded, oldPassword, newPassword string, repo uuid.UUID) (string, error) {
	if len(oldPassword) < 12 || len(oldPassword) > 1024 || len(newPassword) < 12 || len(newPassword) > 1024 {
		return "", fmt.Errorf("Kennwörter müssen 12 bis 1024 Bytes lang sein.")
	}
	var p backupRecoveryPackage
	if len(encoded) > 4096 || json.Unmarshal([]byte(encoded), &p) != nil || p.Version != 1 || p.RepoID != repo.String() || len(p.Salt) != 32 || len(p.Sealed) != 72 {
		return "", fmt.Errorf("Ungültige Schlüsseldatei.")
	}
	wrapper, err := scrypt.Key([]byte(oldPassword), p.Salt, 32768, 8, 1, 32)
	if err != nil {
		return "", err
	}
	defer clear(wrapper)
	cipher, err := chacha20poly1305.NewX(wrapper)
	if err != nil {
		return "", err
	}
	aad := []byte("qdt-backup-key-v1:" + repo.String())
	key, err := cipher.Open(nil, p.Sealed[:24], p.Sealed[24:], aad)
	if err != nil || len(key) != 32 {
		return "", fmt.Errorf("Bisheriges Kennwort falsch oder Schlüsseldatei beschädigt.")
	}
	defer clear(key)
	if _, err = rand.Read(p.Salt); err != nil {
		return "", err
	}
	newWrapper, err := scrypt.Key([]byte(newPassword), p.Salt, 32768, 8, 1, 32)
	if err != nil {
		return "", err
	}
	defer clear(newWrapper)
	cipher, err = chacha20poly1305.NewX(newWrapper)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	p.Sealed = cipher.Seal(nonce, nonce, key, aad)
	result, err := json.Marshal(p)
	return string(result), err
}
