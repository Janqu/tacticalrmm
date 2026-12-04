// Package attachcrypt encrypts stored files with a per-object data key (envelope encryption).
//
// Object format: a 16-byte header ("QDTA", version 1, chunk size, 7-byte nonce prefix)
// followed by AES-256-GCM chunks. Chunk i uses nonce prefix||uint32(i)||last and authenticates
// the header plus the caller's context (object key and row id), so chunks cannot be reordered,
// truncated, or moved to another object. The random 256-bit data key is wrapped with a master
// key under the same context; only the wrapped key and the master key id are stored.
package attachcrypt

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	headerSize = 16
	chunkSize  = 64 << 10
	tagSize    = 16
	version    = 1
)

// ErrAuth means the object, its wrapped key or its context was altered, or the key is wrong.
var ErrAuth = errors.New("attachment authentication failed")

// Keyring holds the active master key and older keys that may still unwrap data keys.
type Keyring struct {
	active string
	keys   map[string][]byte
}

// KeyID is derived from the key itself, so configuration cannot pair a key with the wrong id.
func KeyID(key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("qdt-attachment-key-id"))
	return hex.EncodeToString(mac.Sum(nil)[:6])
}

// NewKeyring takes the active 32-byte key first, then any retired keys.
func NewKeyring(active []byte, old ...[]byte) (*Keyring, error) {
	k := &Keyring{keys: map[string][]byte{}}
	for i, key := range append([][]byte{active}, old...) {
		if len(key) != 32 {
			return nil, errors.New("attachment keys must be 32 bytes")
		}
		id := KeyID(key)
		if i == 0 {
			k.active = id
		}
		k.keys[id] = bytes.Clone(key)
	}
	return k, nil
}

// ParseKey decodes one base64 key (standard or URL alphabet, padding optional).
func ParseKey(text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(text); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	return nil, errors.New("attachment key must be base64 of 32 bytes (openssl rand -base64 32)")
}

// FromEnv reads QDT_ATTACHMENT_KEY or QDT_ATTACHMENT_KEY_FILE (active key) and
// QDT_ATTACHMENT_OLD_KEYS (comma separated) or QDT_ATTACHMENT_OLD_KEYS_FILE (one per line).
// It returns nil when no active key is set. Errors never contain key material.
func FromEnv(getenv func(string) string) (*Keyring, error) {
	active, err := envValue(getenv, "QDT_ATTACHMENT_KEY")
	if err != nil || active == "" {
		return nil, err
	}
	key, err := ParseKey(active)
	if err != nil {
		return nil, fmt.Errorf("QDT_ATTACHMENT_KEY: %w", err)
	}
	oldText, err := envValue(getenv, "QDT_ATTACHMENT_OLD_KEYS")
	if err != nil {
		return nil, err
	}
	var old [][]byte
	for _, field := range strings.FieldsFunc(oldText, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
		if strings.TrimSpace(field) == "" {
			continue
		}
		k, err := ParseKey(field)
		if err != nil {
			return nil, fmt.Errorf("QDT_ATTACHMENT_OLD_KEYS: %w", err)
		}
		old = append(old, k)
	}
	return NewKeyring(key, old...)
}

// envValue reads NAME or the file named by NAME_FILE; setting both is an error.
func envValue(getenv func(string) string, name string) (string, error) {
	value, file := getenv(name), getenv(name+"_FILE")
	if value != "" && file != "" {
		return "", fmt.Errorf("set either %s or %s_FILE", name, name)
	}
	if file == "" {
		return value, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("%s_FILE cannot be read", name)
	}
	return strings.TrimSpace(string(data)), nil
}

// ActiveID names the key new objects are sealed with.
func (k *Keyring) ActiveID() string { return k.active }

// Has reports whether the keyring can unwrap keys of this id.
func (k *Keyring) Has(id string) bool { _, ok := k.keys[id]; return ok }

func gcm(key []byte) cipher.AEAD {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // keys are always 32 bytes here
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return aead
}

func wrapAAD(id string, context []byte) []byte {
	return append([]byte("qdt-attachment-dek\x00"+id+"\x00"), context...)
}

// Seal encrypts plaintext to dst with a fresh data key bound to context.
func (k *Keyring) Seal(dst io.Writer, plaintext io.Reader, context []byte) (keyID string, wrapped []byte, err error) {
	dataKey := make([]byte, 32)
	header := make([]byte, headerSize)
	if _, err := rand.Read(dataKey); err != nil {
		return "", nil, err
	}
	copy(header, "QDTA")
	header[4] = version
	binary.BigEndian.PutUint32(header[5:9], chunkSize)
	if _, err := rand.Read(header[9:]); err != nil {
		return "", nil, err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return "", nil, err
	}
	wrapped = gcm(k.keys[k.active]).Seal(nonce, nonce, dataKey, wrapAAD(k.active, context))
	if _, err := dst.Write(header); err != nil {
		return "", nil, err
	}
	aead, aad := gcm(dataKey), append(bytes.Clone(header), context...)
	in := bufio.NewReaderSize(plaintext, chunkSize+1)
	buf := make([]byte, chunkSize)
	for i := uint32(0); ; i++ {
		n, err := io.ReadFull(in, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return "", nil, err
		}
		last := n < chunkSize
		if !last {
			if _, peek := in.Peek(1); peek == io.EOF {
				last = true
			}
		}
		if _, err := dst.Write(aead.Seal(nil, chunkNonce(header, i, last), buf[:n], aad)); err != nil {
			return "", nil, err
		}
		if last {
			return k.active, wrapped, nil
		}
		if i == ^uint32(0) {
			return "", nil, errors.New("attachment too large")
		}
	}
}

func chunkNonce(header []byte, i uint32, last bool) []byte {
	nonce := make([]byte, 12)
	copy(nonce, header[9:16])
	binary.BigEndian.PutUint32(nonce[7:11], i)
	if last {
		nonce[11] = 1
	}
	return nonce
}

// Open returns a reader of the plaintext. Every chunk is verified before it is returned;
// tampering, truncation, a wrong key or a wrong context surface as ErrAuth from Read.
func (k *Keyring) Open(src io.Reader, keyID string, wrapped, context []byte) (io.Reader, error) {
	master, ok := k.keys[keyID]
	if !ok {
		return nil, fmt.Errorf("attachment key %q is not configured", keyID)
	}
	if len(wrapped) < 12+tagSize {
		return nil, ErrAuth
	}
	dataKey, err := gcm(master).Open(nil, wrapped[:12], wrapped[12:], wrapAAD(keyID, context))
	if err != nil {
		return nil, ErrAuth
	}
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(src, header); err != nil {
		return nil, ErrAuth
	}
	if string(header[:4]) != "QDTA" || header[4] != version || binary.BigEndian.Uint32(header[5:9]) != chunkSize {
		return nil, ErrAuth
	}
	return &reader{src: bufio.NewReaderSize(src, chunkSize+tagSize+1), aead: gcm(dataKey), header: header, aad: append(bytes.Clone(header), context...), buf: make([]byte, chunkSize+tagSize)}, nil
}

type reader struct {
	src     *bufio.Reader
	aead    cipher.AEAD
	header  []byte
	aad     []byte
	buf     []byte
	plain   []byte
	index   uint32
	done    bool
	failure error
}

func (r *reader) Read(p []byte) (int, error) {
	for len(r.plain) == 0 {
		if r.failure != nil {
			return 0, r.failure
		}
		if r.done {
			return 0, io.EOF
		}
		r.failure = r.next()
	}
	n := copy(p, r.plain)
	r.plain = r.plain[n:]
	return n, nil
}

func (r *reader) next() error {
	n, err := io.ReadFull(r.src, r.buf)
	if err != nil && err != io.ErrUnexpectedEOF {
		if err == io.EOF {
			return ErrAuth // missing final chunk
		}
		return err
	}
	last := n < len(r.buf)
	if !last {
		if _, peek := r.src.Peek(1); peek == io.EOF {
			last = true
		}
	}
	plain, err := r.aead.Open(r.buf[:0], chunkNonce(r.header, r.index, last), r.buf[:n], r.aad)
	if err != nil {
		return ErrAuth
	}
	r.plain, r.done = plain, last
	r.index++
	return nil
}
