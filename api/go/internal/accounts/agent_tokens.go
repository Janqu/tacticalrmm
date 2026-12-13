package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// Agent callbacks use DRF's persistent token table, never Knox or API keys.
// Tokens are looked up by key_hash (HashAPIKey); the key column holds plaintext only for
// tokens issued before migration 150 and a non-secret "hashed:" placeholder otherwise.
type AgentTokenPrincipal struct {
	UserID   int64
	AgentID  *int64
	IsActive bool
	// Match says which stored key the request used: "current", "pending" (first use of a
	// rotated token, promoted during authentication) or "previous" (grace window).
	Match            string     `gorm:"column:token_match"`
	TokenCreated     time.Time  `gorm:"column:token_created"`
	PendingCreated   *time.Time `gorm:"column:pending_created"`
	RotationRequired bool       `gorm:"column:rotation_required"`
	VersionChanged   bool       `gorm:"column:version_changed"`
	// Promoted: this request made a pending token current (first use after rotation).
	Promoted bool `gorm:"-"`
}

// ExpiredAgentTokenError: the token matches previous_key_hash, but the grace window is over.
// The agent itself has switched to the new token, so a later use of the old one points to a
// copied token. The response stays a plain "Invalid token." (401).
type ExpiredAgentTokenError struct{ UserID int64 }

func (e *ExpiredAgentTokenError) Error() string { return "Invalid token." }
func (e *ExpiredAgentTokenError) Unwrap() error { return &AuthError{"Invalid token."} }

// AgentTokenGrace keeps the old token valid after the new one was first used, so requests
// already in flight with the old token still succeed.
const AgentTokenGrace = 10 * time.Minute

// AgentTokenPlaceholderPrefix marks key values that are not the token.
const AgentTokenPlaceholderPrefix = "hashed:"

func agentTokenHeader(authorization string) (string, error) {
	parts := strings.FieldsFunc(authorization, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '\v' || r == '\f' })
	if len(parts) == 0 || !strings.EqualFold(parts[0], "Token") {
		return "", &AuthError{"Authentication credentials were not provided."}
	}
	if len(parts) == 1 {
		return "", &AuthError{"Invalid token header. No credentials provided."}
	}
	if len(parts) > 2 {
		return "", &AuthError{"Invalid token header. Token string should not contain spaces."}
	}
	if !utf8.ValidString(parts[1]) {
		return "", &AuthError{"Invalid token header. Token string should not contain invalid characters."}
	}
	return parts[1], nil
}

func AuthenticateAgentToken(ctx context.Context, db *gorm.DB, authorization string) (*AgentTokenPrincipal, error) {
	key, err := agentTokenHeader(authorization)
	if err != nil {
		return nil, err
	}
	hash := HashAPIKey(key)
	var user AgentTokenPrincipal
	err = db.WithContext(ctx).Table("authtoken_token t").Joins("JOIN accounts_user u ON u.id=t.user_id").Joins("LEFT JOIN agents_agent a ON a.id=u.agent_id").
		Select(`u.id AS user_id,u.agent_id,u.is_active,t.created AS token_created,t.pending_created,t.rotation_required,
 (a.version IS NOT NULL AND a.version<>'' AND t.rotated_version IS DISTINCT FROM a.version) AS version_changed,
 CASE WHEN t.key_hash=@h THEN 'current' WHEN t.pending_key_hash=@h THEN 'pending' ELSE 'previous' END AS token_match`, sql.Named("h", hash)).
		Where("t.key_hash=@h OR t.pending_key_hash=@h OR (t.previous_key_hash=@h AND t.previous_valid_until>now())", sql.Named("h", hash)).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		var stale struct{ UserID int64 }
		if db.WithContext(ctx).Table("authtoken_token").Select("user_id").
			Where("previous_key_hash=? AND previous_valid_until<=now()", hash).Take(&stale).Error == nil {
			return nil, &ExpiredAgentTokenError{UserID: stale.UserID}
		}
	}
	if err != nil {
		return nil, authLookupError(err)
	}
	if !user.IsActive {
		return nil, &AuthError{"User inactive or deleted."}
	}
	if user.Match == "pending" {
		if err := promoteAgentToken(ctx, db, user.UserID, hash); err != nil {
			return nil, err
		}
		user.TokenCreated, user.PendingCreated, user.RotationRequired, user.VersionChanged = time.Now(), nil, false, false
		user.Promoted = true
	}
	return &user, nil
}

// promoteAgentToken makes a rotated token current on its first use. The old token stays
// valid for AgentTokenGrace and a legacy plaintext key is replaced by a placeholder.
// Changing key_hash ends the agent's device sessions (trigger from migration 150).
func promoteAgentToken(ctx context.Context, db *gorm.DB, userID int64, hash string) error {
	return db.WithContext(ctx).Exec(`UPDATE authtoken_token SET previous_key_hash=key_hash, previous_valid_until=now()+make_interval(secs => ?),
 key_hash=pending_key_hash, nats_password_hash=pending_nats_password_hash,
 key=CASE WHEN key LIKE 'hashed:%' THEN key ELSE 'hashed:'||replace(gen_random_uuid()::text,'-','') END,
 pending_key_hash=NULL, pending_nats_password_hash=NULL, pending_created=NULL, rotation_required=false, created=now(),
 rotated_version=(SELECT a.version FROM accounts_user u JOIN agents_agent a ON a.id=u.agent_id WHERE u.id=authtoken_token.user_id)
 WHERE user_id=? AND pending_key_hash=?`, AgentTokenGrace.Seconds(), userID, hash).Error
}

// NewAgentToken returns a fresh token in the DRF format (40 hex characters), the placeholder
// stored in the key column, its lookup hash and its NATS bcrypt hash. The token itself is
// never stored.
func NewAgentToken() (token, placeholder, hash, natsHash string, err error) {
	var raw [20]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return
	}
	token = hex.EncodeToString(raw[:])
	var tag [16]byte
	if _, err = rand.Read(tag[:]); err != nil {
		return
	}
	placeholder = AgentTokenPlaceholderPrefix + hex.EncodeToString(tag[:])
	// MinCost: 160-bit random tokens, not passwords (see agentbus.Provisioner).
	bcryptHash, err := bcrypt.GenerateFromPassword([]byte(token), bcrypt.MinCost)
	return token, placeholder, HashAPIKey(token), string(bcryptHash), err
}
