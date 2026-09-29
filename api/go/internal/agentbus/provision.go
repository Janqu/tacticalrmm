package agentbus

import (
	"bytes"
	"context"
	"crypto/sha256"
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

type brokerCredential struct {
	AgentID string
	Token   string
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
	hashes                             map[string]passwordHash
}

// NewProvisioner configures the atomic NATS authorization include writer.
func NewProvisioner(path, serviceUser, servicePassword string) (*Provisioner, error) {
	if path == "" || serviceUser == "" || servicePassword == "" || len(servicePassword) > 72 {
		return nil, errors.New("invalid NATS provisioning configuration")
	}
	return &Provisioner{path: path, serviceUser: serviceUser, servicePassword: servicePassword, hashes: make(map[string]passwordHash)}, nil
}

// Run reconciles every two seconds. Call Sync before starting the broker, then
// Run in one goroutine; methods must not be called concurrently. The broker must
// reload the include on replacement. Database failure preserves the last config.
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
		case <-ticker.C:
			if err := p.Sync(ctx, db); err != nil && ctx.Err() == nil {
				// Do not log database errors or credentials from generated configuration.
				logger.Error("NATS credential synchronization failed")
			}
		}
	}
}

func (p *Provisioner) Sync(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return errors.New("missing NATS credential database")
	}
	var credentials []brokerCredential
	if err := db.WithContext(ctx).Raw(`SELECT a.agent_id, t.key AS token
		FROM agents_agent a JOIN accounts_user u ON u.agent_id = a.id
		JOIN authtoken_token t ON t.user_id = u.id
		WHERE u.is_active = true AND u.username = a.agent_id ORDER BY a.agent_id`).Scan(&credentials).Error; err != nil {
		return errors.New("cannot read NATS credentials")
	}
	return p.write(credentials)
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
			hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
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
		if !literalSubject(id) || strings.HasPrefix(id, "_") || id == p.serviceUser || credential.Token == "" || len(credential.Token) > 72 {
			continue
		}
		if _, duplicate := next[id]; duplicate {
			return errors.New("duplicate NATS identity")
		}
		agent, err := user(id, credential.Token)
		if err != nil {
			return err
		}
		// ponytail: shared unpredictable reply inboxes until telemetry and RPC use
		// separate subjects; allow_responses would let self-published requests
		// grant arbitrary cross-agent publication rights.
		agent.Permissions = &brokerPermissions{Publish: []string{id, "_INBOX.>"}, Subscribe: []string{id}}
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
