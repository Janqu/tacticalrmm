package httpapi

import (
	"bytes"
	"errors"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
)

func testCredentialKeys(t *testing.T) *attachcrypt.Keyring {
	t.Helper()
	keys, err := attachcrypt.NewKeyring(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestCredentialSealBindsRowID(t *testing.T) {
	keys := testCredentialKeys(t)
	seal := func(id int64, password string) assetCredential {
		ciphertext, keyID, wrapped, err := sealCredential(keys, id, credentialSecret{Password: password, Note: "Notiz"})
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(ciphertext, []byte(password)) || bytes.Contains(wrapped, []byte(password)) {
			t.Fatal("secret stored in plaintext")
		}
		return assetCredential{ID: id, SecretCiphertext: ciphertext, SecretKeyID: keyID, SecretWrapped: wrapped}
	}
	one, two := seal(1, "geheim-1"), seal(2, "geheim-2")
	if secret, err := openCredential(keys, one); err != nil || secret != (credentialSecret{Password: "geheim-1", Note: "Notiz"}) {
		t.Fatalf("round trip: %+v %v", secret, err)
	}
	// Ciphertext and wrapped key moved to another row no longer open.
	swapped := two
	swapped.SecretCiphertext, swapped.SecretKeyID, swapped.SecretWrapped = one.SecretCiphertext, one.SecretKeyID, one.SecretWrapped
	if _, err := openCredential(keys, swapped); !errors.Is(err, attachcrypt.ErrAuth) {
		t.Fatalf("swapped ciphertext opened: %v", err)
	}
	// Nor can a credential be read as documentation media of the same id.
	if _, err := keys.Open(bytes.NewReader(one.SecretCiphertext), one.SecretKeyID, one.SecretWrapped, mediaContext("", 1)); err == nil {
		t.Fatal("credential opened as media")
	}
	other, _ := attachcrypt.NewKeyring(bytes.Repeat([]byte{8}, 32))
	if _, err := openCredential(other, one); err == nil {
		t.Fatal("opened with a foreign key")
	}
}
