package agentbus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// brokerCredential is one agent's NATS login. Hash is the stored bcrypt of the token
// (migration 150); Token is the legacy plaintext key, used only while Hash is missing.
type brokerCredential struct {
	UserID  int64
	AgentID string
	Token   string
	Hash    string
	// CheckinSubject: the agent's last check-in arrived on <id>.checkin.
	CheckinSubject bool
}

type brokerUser struct {
	User        string             `json:"user"`
	Password    string             `json:"password"`
	Permissions *brokerPermissions `json:"permissions,omitempty"`
}

type brokerPermissions struct {
	Publish   []string `json:"publish"`
	Subscribe []string `json:"subscribe"`
}

type passwordHash struct {
	digest [32]byte
	hash   string
}

type Provisioner struct {
	path, serviceUser, servicePassword string
	// StrictPublish is AGENT_BUS_STRICT_PUBLISH: "" strict for agents that
	// check in on <id>.checkin, "off" never, "all" for every agent.
	StrictPublish string
	hashes        map[string]passwordHash
	reload        chan chan error
}

// NewProvisioner configures the atomic NATS authorization include writer.
func NewProvisioner(path, serviceUser, servicePassword string) (*Provisioner, error) {
	if path == "" || serviceUser == "" || servicePassword == "" || len(servicePassword) > 72 {
		return nil, errors.New("invalid NATS provisioning configuration")
	}
	return &Provisioner{path: path, serviceUser: serviceUser, servicePassword: servicePassword, hashes: make(map[string]passwordHash), reload: make(chan chan error)}, nil
}

// Run reconciles every two seconds and on Reload. Call Sync before starting the
// broker, then Run in one goroutine; Sync must not be called concurrently with
// Run (Reload is safe). The broker must reload the include on replacement.
// Database failure preserves the last config.
func (p *Provisioner) Run(ctx context.Context, db *gorm.DB, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case reply := <-p.reload:
			reply <- p.Sync(ctx, db)
		case <-ticker.C:
			if err := p.Sync(ctx, db); err != nil && ctx.Err() == nil {
				// Do not log database errors or credentials from generated configuration.
				logger.Error("NATS credential synchronization failed")
			}
		}
	}
}

// Reload synchronizes immediately on the Run goroutine (serialized with the
// periodic synchronization) and returns its result: reload_nats() after a
// committed change to which agents may authenticate.
func (p *Provisioner) Reload(ctx context.Context) error {
	reply := make(chan error, 1)
	select {
	case p.reload <- reply:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Provisioner) Sync(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return errors.New("missing NATS credential database")
	}
	var credentials []brokerCredential
	if err := db.WithContext(ctx).Raw(`SELECT u.id AS user_id, a.agent_id,
		CASE WHEN t.key LIKE 'hashed:%' THEN '' ELSE t.key END AS token, COALESCE(t.nats_password_hash,'') AS hash,
		COALESCE(a.remote_control->>'telemetry_checkin' = 'true', false) AS checkin_subject
		FROM agents_agent a JOIN accounts_user u ON u.agent_id = a.id
		JOIN authtoken_token t ON t.user_id = u.id
		WHERE u.is_active = true AND u.username = a.agent_id ORDER BY a.agent_id`).Scan(&credentials).Error; err != nil {
		return errors.New("cannot read NATS credentials")
	}
	if err := p.write(credentials); err != nil {
		return err
	}
	// Persist bcrypt hashes of legacy plaintext keys, so the plaintext can be dropped later
	// (see deploy/SECRETS_AT_REST.md). Only rows whose key is unchanged are updated.
	for _, credential := range credentials {
		cached, ok := p.hashes[credential.AgentID]
		if credential.Hash != "" || credential.Token == "" || !ok {
			continue
		}
		if err := db.WithContext(ctx).Exec(`UPDATE authtoken_token SET nats_password_hash=? WHERE user_id=? AND nats_password_hash IS NULL AND key=?`,
			cached.hash, credential.UserID, credential.Token).Error; err != nil {
			return errors.New("cannot store NATS credential hash")
		}
	}
	return nil
}

func (p *Provisioner) write(credentials []brokerCredential) error {
	next := make(map[string]passwordHash, len(credentials)+1)
	user := func(name, password string) (brokerUser, error) {
		if password == "" || len(password) > 72 {
			return brokerUser{}, errors.New("invalid NATS credential")
		}
		digest := sha256.Sum256([]byte(password))
		cached, ok := p.hashes[name]
		if !ok || cached.digest != digest {
			// Agent credentials are 160-bit DRF tokens; 64-hex service credentials
			// are 256-bit random secrets. These are not human passwords.
			// MinCost avoids a broker-wide reauthentication stall on a 600-agent reload.
			cost := bcrypt.DefaultCost
			if (name != p.serviceUser && len(password) == 40) || (name == p.serviceUser && len(password) == 64) {
				if _, err := hex.DecodeString(password); err == nil {
					cost = bcrypt.MinCost
				}
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
			if err != nil {
				return brokerUser{}, errors.New("cannot hash NATS credential")
			}
			cached = passwordHash{digest: digest, hash: string(hash)}
		}
		next[name] = cached
		return brokerUser{User: name, Password: cached.hash}, nil
	}
	service, err := user(p.serviceUser, p.servicePassword)
	if err != nil {
		return err
	}
	users := []brokerUser{service}
	for _, credential := range credentials {
		id := credential.AgentID
		// Reserved subjects cannot be agent identities. Invalid records are
		// excluded so one corrupt row cannot prevent revoking another agent.
		if !literalSubject(id) || strings.HasPrefix(id, "_") || id == p.serviceUser || (credential.Hash == "" && (credential.Token == "" || len(credential.Token) > 72)) {
			continue
		}
		if _, duplicate := next[id]; duplicate {
			return errors.New("duplicate NATS identity")
		}
		var agent brokerUser
		if credential.Hash != "" {
			if !strings.HasPrefix(credential.Hash, "$2") {
				continue
			}
			next[id] = passwordHash{hash: credential.Hash}
			agent = brokerUser{User: id, Password: credential.Hash}
		} else if agent, err = user(id, credential.Token); err != nil {
			return err
		}
		agent.Permissions = &brokerPermissions{Publish: agentPublish(id, p.strict(credential)), Subscribe: []string{id}}
		users = append(users, agent)
	}
	// NATS config accepts JSON but not Go JSON HTML escapes such as \u003e.
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	err = encoder.Encode(map[string]any{"authorization": map[string]any{"users": users}})
	if err != nil {
		return err
	}
	data := encoded.Bytes()
	if previous, err := os.ReadFile(p.path); err == nil && bytes.Equal(previous, data) {
		if err := os.Chmod(p.path, 0600); err != nil {
			return err
		}
		p.hashes = next
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(p.path), ".nats-auth-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(file.Name(), p.path); err != nil {
		return err
	}
	p.hashes = next
	return nil
}

func (p *Provisioner) strict(credential brokerCredential) bool {
	switch p.StrictPublish {
	case "off":
		return false
	case "all":
		return true
	}
	return credential.CheckinSubject
}

// agentPublish: <id> is the agent's own RPC subject. Publishing there let
// anyone holding the agent token send it commands (rawcmd as SYSTEM/root),
// so agents that check in on <id>.checkin lose it. Replies go only to the
// server's per-agent inboxes (Client.requestBytes); allow_responses would let
// self-published requests grant cross-agent publication rights.
// <id>.cmdoutput.<cmd_id> carries streamed rawcmd output (ws_agent_cmd.go).
func agentPublish(id string, strict bool) []string {
	publish := []string{id + ".checkin", id + ".terminal.*", id + ".remote.*", id + ".cmdoutput.*", "_INBOX." + id + ".>"}
	if strict {
		return publish
	}
	return append([]string{id}, publish...)
}
