package accounts

import (
	"crypto/hmac"
	"crypto/rand"
	"errors"
	"math/big"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// LoadSession reads an unexpired Django database session. A missing, expired
// or tampered session yields an empty Session and empty data, as in Django.
func LoadSession(tx *gorm.DB, key, secret string, now time.Time, lock bool) (Session, map[string]any, error) {
	var session Session
	if len(key) < 8 || len(key) > 40 {
		return Session{}, map[string]any{}, nil
	}
	query := tx.Where("session_key = ? AND expire_date > ?", key, now)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := query.First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Session{}, map[string]any{}, nil
	}
	if err != nil {
		return Session{}, nil, err
	}
	return session, decodeSession(session.SessionData, secret), nil
}

// SaveSession stores data under session.SessionKey, creating a new random key
// when the session has none. The expiry is the default two-week cookie age.
func SaveSession(tx *gorm.DB, session *Session, data map[string]any, secret string, now time.Time) error {
	encoded, err := encodeSession(data, secret, now)
	if err != nil {
		return err
	}
	session.SessionData, session.ExpireDate = encoded, now.Add(SessionAge)
	session.CookieMaxAge = int(SessionAge.Seconds())
	if session.SessionKey != "" {
		result := tx.Model(&Session{}).Where("session_key = ?", session.SessionKey).Updates(map[string]any{"session_data": session.SessionData, "expire_date": session.ExpireDate})
		if result.Error != nil || result.RowsAffected == 1 {
			return result.Error
		}
	} else {
		key, err := randomLowerString(32)
		if err != nil {
			return err
		}
		session.SessionKey = key
	}
	return tx.Create(session).Error
}

// AuthenticateSession reproduces django.contrib.auth.get_user for the
// ModelBackend: the stored user must exist, be active and match the session
// password hash.
func AuthenticateSession(tx *gorm.DB, data map[string]any, secret string) (*User, error) {
	id, _ := data["_auth_user_id"].(string)
	backend, _ := data["_auth_user_backend"].(string)
	hash, _ := data["_auth_user_hash"].(string)
	pk, err := strconv.ParseInt(id, 10, 64)
	if err != nil || backend != "django.contrib.auth.backends.ModelBackend" || hash == "" {
		return nil, nil
	}
	var user User
	if err := tx.Where("id = ?", pk).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if !user.IsActive || !hmac.Equal([]byte(hash), []byte(SessionAuthHash(user.Password, secret))) {
		return nil, nil
	}
	return &user, nil
}

// LoginSessionData returns Django's authenticated-session keys.
func LoginSessionData(user User, secret string) map[string]any {
	return map[string]any{
		"_auth_user_id":      strconv.FormatInt(user.ID, 10),
		"_auth_user_backend": "django.contrib.auth.backends.ModelBackend",
		"_auth_user_hash":    SessionAuthHash(user.Password, secret),
	}
}

func randomLowerString(length int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	value := make([]byte, length)
	for i := range value {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		value[i] = alphabet[n.Int64()]
	}
	return string(value), nil
}
