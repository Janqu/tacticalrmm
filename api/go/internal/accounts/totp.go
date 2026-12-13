package accounts

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
)

// totpWindow allows one 30-second step of clock drift in either direction.
const totpWindow = 1

// MatchTOTP matches PyOTP's six digits and 30-second step within +/-1 step and
// returns the matched step. An absent secret always fails, including during setup.
func MatchTOTP(secret, token string, at time.Time) (int64, bool) {
	if secret == "" || len(secret) > 256 || strings.ContainsAny(secret, "\r\n") || len(token) > 64 || at.Unix() < 0 {
		return 0, false
	}
	secret = strings.ToUpper(secret)
	secret += strings.Repeat("=", (8-len(secret)%8)%8)
	key, err := base32.StdEncoding.DecodeString(secret)
	if err != nil || len(key) == 0 {
		return 0, false
	}
	token = norm.NFKC.String(token)
	if len(token) != 6 {
		return 0, false
	}
	matched, step := 0, int64(0)
	for offset := int64(-totpWindow); offset <= totpWindow; offset++ {
		counter := at.Unix()/30 + offset
		if counter < 0 {
			continue
		}
		var input [8]byte
		binary.BigEndian.PutUint64(input[:], uint64(counter))
		mac := hmac.New(sha1.New, key)
		_, _ = mac.Write(input[:])
		digest := mac.Sum(nil)
		start := digest[len(digest)-1] & 15
		code := (binary.BigEndian.Uint32(digest[start:start+4]) & 0x7fffffff) % 1000000
		if subtle.ConstantTimeCompare([]byte(token), []byte(fmt.Sprintf("%06d", code))) == 1 {
			matched, step = 1, counter
		}
	}
	return step, matched == 1
}

// ConsumeTOTP verifies token and records its step for the user; a step at or
// before the last accepted one is rejected, so every code works only once.
func ConsumeTOTP(db *gorm.DB, userID int64, secret, token string, at time.Time) (bool, error) {
	step, ok := MatchTOTP(secret, token, at)
	if !ok {
		return false, nil
	}
	result := db.Exec("UPDATE accounts_user SET totp_last_counter = ? WHERE id = ? AND (totp_last_counter IS NULL OR totp_last_counter < ?)", step, userID, step)
	return result.RowsAffected == 1, result.Error
}

func GenerateTOTPKey() (string, error) {
	var secret [20]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret[:]), nil
}

// Match PyOTP's default SHA-1 / 6-digit / 30-second provisioning URI, including
// quoting and parameter order (the frontend receives the entire URI as a string).
func TOTPProvisioningURI(secret, username, issuer string) string {
	quote := func(value string) string {
		return strings.ReplaceAll(strings.ReplaceAll(url.QueryEscape(value), "+", "%20"), "%2F", "/")
	}
	return "otpauth://totp/" + quote(issuer) + ":" + quote(username) + "?secret=" + quote(secret) + "&issuer=" + strings.ReplaceAll(url.QueryEscape(issuer), "+", "%20")
}
