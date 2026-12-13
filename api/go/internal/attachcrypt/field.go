package attachcrypt

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"strconv"
	"strings"
)

// Short secrets (tokens, passwords, TOTP keys) are sealed into their existing text or bytea
// column as "qdtsec1:<key id>:<base64 wrapped key>:<base64 object>". The object is a normal
// Seal object bound to FieldContext, so a value copied to another row or column fails to open.
// Values without the prefix are legacy plaintext and are returned unchanged until sealed.
const FieldPrefix = "qdtsec1:"

// ErrNoKeyring means a sealed value was read, or a secret written, without QDT_ATTACHMENT_KEY.
var ErrNoKeyring = errors.New("database secrets need QDT_ATTACHMENT_KEY; refusing to read or write them without it")

// FieldContext binds a sealed value to its table, row and column.
func FieldContext(table string, id int64, column string) []byte {
	return []byte("db-field:" + table + ":" + strconv.FormatInt(id, 10) + ":" + column)
}

// IsSealedField reports whether value is in the sealed field format.
func IsSealedField(value string) bool { return strings.HasPrefix(value, FieldPrefix) }

// SealField seals plain. An empty value stays empty so "is it set" checks keep working.
// A nil keyring is an error: secrets are never written as plaintext.
func (k *Keyring) SealField(plain string, context []byte) (string, error) {
	if plain == "" {
		return "", nil
	}
	if k == nil {
		return "", ErrNoKeyring
	}
	var out bytes.Buffer
	id, wrapped, err := k.Seal(&out, strings.NewReader(plain), context)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return FieldPrefix + id + ":" + enc.EncodeToString(wrapped) + ":" + enc.EncodeToString(out.Bytes()), nil
}

// OpenField returns the plaintext of a sealed value and legacy plaintext unchanged.
func (k *Keyring) OpenField(value string, context []byte) (string, error) {
	if !IsSealedField(value) {
		return value, nil
	}
	if k == nil {
		return "", ErrNoKeyring
	}
	parts := strings.Split(value[len(FieldPrefix):], ":")
	if len(parts) != 3 {
		return "", ErrAuth
	}
	enc := base64.RawStdEncoding
	wrapped, err1 := enc.DecodeString(parts[1])
	object, err2 := enc.DecodeString(parts[2])
	if err1 != nil || err2 != nil {
		return "", ErrAuth
	}
	reader, err := k.Open(bytes.NewReader(object), parts[0], wrapped, context)
	if err != nil {
		return "", err
	}
	plain, err := io.ReadAll(reader)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
