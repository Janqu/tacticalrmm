package mesh

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha3"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

func LoginToken(user, key string) (string, error) {
	decoded, err := hex.DecodeString(key)
	if err != nil || len(decoded) != 80 {
		return "", errors.New("invalid MeshCentral login key")
	}
	message, err := json.Marshal(struct {
		Action int    `json:"a"`
		User   string `json:"u"`
		Time   int64  `json:"time"`
	}{3, cases.Lower(language.Und).String(user), time.Now().Unix()})
	if err != nil {
		return "", err
	}
	hash := sha3.Sum384(decoded[:48])
	plain := append(hash[:], message...)
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	plain = append(plain, bytes.Repeat([]byte{byte(padding)}, padding)...)
	block, err := aes.NewCipher(decoded[48:])
	if err != nil {
		return "", errors.New("invalid MeshCentral login key")
	}
	wire := make([]byte, aes.BlockSize+len(plain))
	if _, err := rand.Read(wire[:aes.BlockSize]); err != nil {
		return "", err
	}
	cipher.NewCBCEncrypter(block, wire[:aes.BlockSize]).CryptBlocks(wire[aes.BlockSize:], plain)
	return meshBase64.EncodeToString(wire), nil
}
