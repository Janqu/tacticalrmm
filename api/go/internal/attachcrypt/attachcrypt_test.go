package attachcrypt

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func key(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func seal(t *testing.T, k *Keyring, plain, ctx []byte) ([]byte, string, []byte) {
	t.Helper()
	var out bytes.Buffer
	id, wrapped, err := k.Seal(&out, bytes.NewReader(plain), ctx)
	if err != nil {
		t.Fatal(err)
	}
	return out.Bytes(), id, wrapped
}

func open(k *Keyring, obj []byte, id string, wrapped, ctx []byte) ([]byte, error) {
	r, err := k.Open(bytes.NewReader(obj), id, wrapped, ctx)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func TestRoundTripSizes(t *testing.T) {
	k, _ := NewKeyring(key(t))
	ctx := []byte("prefix/attachments/abc\x0042")
	for _, size := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 3*chunkSize + 7} {
		plain := make([]byte, size)
		rand.Read(plain)
		obj, id, wrapped := seal(t, k, plain, ctx)
		if bytes.Contains(obj, plain) && size > 16 {
			t.Fatal("plaintext visible in object")
		}
		got, err := open(k, obj, id, wrapped, ctx)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("size %d: %v", size, err)
		}
	}
}

func TestTamperWrongKeyAndSwap(t *testing.T) {
	k, _ := NewKeyring(key(t))
	ctx := []byte("p/a/1\x001")
	plain := bytes.Repeat([]byte("secret "), chunkSize/3)
	obj, id, wrapped := seal(t, k, plain, ctx)
	mustFail := func(name string, got []byte, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s accepted (%d bytes)", name, len(got))
		}
	}
	for _, pos := range []int{0, 5, 10, headerSize + 3, len(obj) - 1} {
		bad := bytes.Clone(obj)
		bad[pos] ^= 1
		got, err := open(k, bad, id, wrapped, ctx)
		mustFail("flipped byte", got, err)
	}
	got, err := open(k, obj[:len(obj)-1], id, wrapped, ctx)
	mustFail("truncated tail", got, err)
	got, err = open(k, obj[:headerSize+chunkSize+tagSize], id, wrapped, ctx)
	if err == nil || !errors.Is(err, ErrAuth) {
		mustFail("dropped final chunk", got, err)
	}
	badWrap := bytes.Clone(wrapped)
	badWrap[20] ^= 1
	got, err = open(k, obj, id, badWrap, ctx)
	mustFail("wrapped key altered", got, err)
	other, _ := NewKeyring(key(t))
	if _, err := open(other, obj, id, wrapped, ctx); err == nil {
		t.Fatal("unknown key id accepted")
	}
	sameID := &Keyring{active: id, keys: map[string][]byte{id: key(t)}}
	got, err = open(sameID, obj, id, wrapped, ctx)
	mustFail("wrong master key", got, err)
	// AAD swap: the same object/key under another object key or row id must not open.
	for _, swapped := range [][]byte{[]byte("p/a/2\x001"), []byte("p/a/1\x002")} {
		got, err = open(k, obj, id, wrapped, swapped)
		mustFail("swapped context", got, err)
	}
	// Two objects: header and chunks of one cannot be combined with the other's key.
	obj2, id2, wrapped2 := seal(t, k, plain, []byte("p/a/2\x002"))
	got, err = open(k, obj2, id2, wrapped, ctx)
	mustFail("other object's body", got, err)
	_ = wrapped2
}

func TestRotation(t *testing.T) {
	oldKey, newKey := key(t), key(t)
	before, _ := NewKeyring(oldKey)
	obj, id, wrapped := seal(t, before, []byte("old file"), []byte("c"))
	after, err := NewKeyring(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if after.ActiveID() == id || !after.Has(id) {
		t.Fatal("rotation ids")
	}
	if got, err := open(after, obj, id, wrapped, []byte("c")); err != nil || string(got) != "old file" {
		t.Fatalf("old object after rotation: %v", err)
	}
	obj2, id2, wrapped2 := seal(t, after, []byte("new file"), []byte("c"))
	if id2 != after.ActiveID() {
		t.Fatal("new objects must use the active key")
	}
	if _, err := open(before, obj2, id2, wrapped2, []byte("c")); err == nil {
		t.Fatal("old keyring opened new object")
	}
}

func TestFromEnv(t *testing.T) {
	k1, k2 := key(t), key(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "key")
	os.WriteFile(file, []byte(base64.StdEncoding.EncodeToString(k1)+"\n"), 0o600)
	env := map[string]string{"QDT_ATTACHMENT_KEY_FILE": file, "QDT_ATTACHMENT_OLD_KEYS": base64.StdEncoding.EncodeToString(k2)}
	ring, err := FromEnv(func(n string) string { return env[n] })
	if err != nil || ring.ActiveID() != KeyID(k1) || !ring.Has(KeyID(k2)) {
		t.Fatalf("env keyring: %v", err)
	}
	if ring, err := FromEnv(func(string) string { return "" }); ring != nil || err != nil {
		t.Fatal("no key must mean no keyring")
	}
	secret := "c2hvcnQ="
	_, err = FromEnv(func(n string) string { return map[string]string{"QDT_ATTACHMENT_KEY": secret}[n] })
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("short key: %v", err)
	}
	env["QDT_ATTACHMENT_KEY"] = base64.StdEncoding.EncodeToString(k1)
	if _, err := FromEnv(func(n string) string { return env[n] }); err == nil {
		t.Fatal("key and key file together accepted")
	}
}
