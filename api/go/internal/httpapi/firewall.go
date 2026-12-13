package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// OPNsense firewalls (agent plat "freebsd"): live status, config.xml versions
// and a small set of service/firmware actions. config.xml carries secrets, so
// every config route is admin-only, audited and never cached or logged.
// Stored versions are the agent's gzip stream sealed with the attachment
// keyring (QDT_ATTACHMENT_KEY); without that key nothing is captured.

const (
	firewallConfigMax      = 10 << 20
	firewallConfigKeep     = 50
	firewallDiffMax        = 2 << 20
	firewallDiffMaxEdits   = 1000
	firewallOutputMax      = 64 << 10
	firewallStatusTimeout  = 60 * time.Second
	firewallConfigTimeout  = 60 * time.Second
	firewallActionTimeout  = 185 * time.Second // below the 200 s server WriteTimeout; the agent starts firmware updates and returns
	firewallNotSupported   = "This agent is not an OPNsense firewall."
	firewallInvalidReply   = "Invalid firewall reply from agent."
	firewallListLimit      = 1000
	firewallAgentErrorSize = 500
	firewallNoKey          = "Verschlüsselung nicht eingerichtet (QDT_ATTACHMENT_KEY). Firewall-Konfigurationen werden nicht unverschlüsselt gespeichert."
	firewallUnreadable     = "Stored firewall configuration cannot be read."
)

var (
	firewallSHA       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	firewallService   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	firewallServiceID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	firewallActions   = map[string]bool{"service_start": true, "service_stop": true, "service_restart": true, "firmware_check": true, "firmware_update": true}
)

func (s *Server) registerFirewall(app *fiber.App) {
	app.Get("/agents/:agent_id/firewall/status/", s.authenticate, require("can_list_agents"), s.firewallStatus)
	app.Get("/agents/:agent_id/firewall/configs/", s.authenticate, s.firewallConfigs)
	app.Post("/agents/:agent_id/firewall/configs/capture/", s.authenticate, s.firewallCapture)
	app.Get("/agents/:agent_id/firewall/configs/:id/", s.authenticate, s.firewallConfig)
	app.Get("/agents/:agent_id/firewall/configs/:id/diff/", s.authenticate, s.firewallDiff)
	app.Post("/agents/:agent_id/firewall/configs/:id/export/", s.authenticate, s.firewallExport)
	app.Post("/agents/:agent_id/firewall/actions/", s.authenticate, s.firewallAction)
}

// ---------------------------------------------------------------- agent replies

type firewallGateway struct {
	Name      string   `json:"name"`
	Interface string   `json:"interface"`
	Address   string   `json:"address"`
	Monitor   string   `json:"monitor"`
	Status    string   `json:"status"`
	DelayMS   *float64 `json:"delay_ms"`
	StddevMS  *float64 `json:"stddev_ms"`
	LossPct   *float64 `json:"loss_pct"`
}

type firewallVHID struct {
	Interface string `json:"interface"`
	VHID      int    `json:"vhid"`
	Status    string `json:"status"`
	Address   string `json:"address"`
}

type firewallCARP struct {
	Enabled  bool           `json:"enabled"`
	Demotion int            `json:"demotion"`
	VHIDs    []firewallVHID `json:"vhids"`
}

type firewallTunnel struct {
	Kind          string     `json:"kind"`
	Name          string     `json:"name"`
	Peer          string     `json:"peer"`
	Status        string     `json:"status"`
	LastHandshake *time.Time `json:"last_handshake"`
	RxBytes       *int64     `json:"rx_bytes"`
	TxBytes       *int64     `json:"tx_bytes"`
}

type firewallServiceInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Running     bool   `json:"running"`
	Locked      bool   `json:"locked"`
}

type firewallFirmware struct {
	CheckedAt        *time.Time `json:"checked_at"`
	UpdatesAvailable bool       `json:"updates_available"`
	UpgradeMajor     string     `json:"upgrade_major"`
	Packages         int        `json:"packages"`
	NeedsReboot      bool       `json:"needs_reboot"`
	Status           string     `json:"status"`
}

type firewallStatusReply struct {
	Supported    bool                  `json:"supported"`
	Appliance    string                `json:"appliance"`
	Version      string                `json:"version"`
	CheckedAt    time.Time             `json:"checked_at,omitzero"`
	Gateways     []firewallGateway     `json:"gateways"`
	CARP         *firewallCARP         `json:"carp"`
	Tunnels      []firewallTunnel      `json:"tunnels"`
	Services     []firewallServiceInfo `json:"services"`
	Firmware     *firewallFirmware     `json:"firmware"`
	ConfigSHA256 string                `json:"config_sha256"`
	Errors       []string              `json:"errors"`
}

type firewallConfigReply struct {
	Supported bool      `json:"supported"`
	SHA256    string    `json:"sha256"`
	Modified  time.Time `json:"modified"`
	Size      int       `json:"size"`
	Unchanged bool      `json:"unchanged"`
	DataB64   string    `json:"data_b64"`
	Error     string    `json:"error"`
}

type firewallActionReply struct {
	Supported *bool  `json:"supported,omitempty"`
	OK        bool   `json:"ok"`
	Action    string `json:"action"`
	Output    string `json:"output"`
	Error     string `json:"error"`
}

// decodeFirewallReply maps transport errors and turns the MessagePack map into
// out through JSON, which also parses the RFC 3339 times.
func decodeFirewallReply(reply any, requestErr error, out any) error {
	if errors.Is(requestErr, agentbus.ErrTimeout) {
		return fiber.NewError(504, "The firewall did not answer in time.")
	}
	if errors.Is(requestErr, agentbus.ErrUnavailable) {
		return fiber.NewError(503, "Agent is unavailable.")
	}
	if requestErr != nil {
		return fiber.NewError(502, firewallInvalidReply)
	}
	if _, ok := reply.(map[string]any); !ok {
		return fiber.NewError(502, firewallInvalidReply)
	}
	data, err := json.Marshal(reply)
	if err != nil || json.Unmarshal(data, out) != nil {
		return fiber.NewError(502, firewallInvalidReply)
	}
	return nil
}

func decodeFirewallStatus(reply any, requestErr error) (*firewallStatusReply, error) {
	var st firewallStatusReply
	if err := decodeFirewallReply(reply, requestErr, &st); err != nil {
		return nil, err
	}
	if st.Supported && st.CheckedAt.IsZero() {
		return nil, fiber.NewError(502, firewallInvalidReply)
	}
	if len(st.Gateways) > firewallListLimit || len(st.Tunnels) > firewallListLimit || len(st.Services) > firewallListLimit || len(st.Errors) > firewallListLimit ||
		st.CARP != nil && len(st.CARP.VHIDs) > firewallListLimit {
		return nil, fiber.NewError(502, firewallInvalidReply)
	}
	if st.Gateways == nil {
		st.Gateways = []firewallGateway{}
	}
	if st.Tunnels == nil {
		st.Tunnels = []firewallTunnel{}
	}
	if st.Services == nil {
		st.Services = []firewallServiceInfo{}
	}
	if st.Errors == nil {
		st.Errors = []string{}
	}
	if st.CARP != nil && st.CARP.VHIDs == nil {
		st.CARP.VHIDs = []firewallVHID{}
	}
	return &st, nil
}

// firewallCapture is a verified config.xml reply. gz is nil when the agent
// reported the known hash or is not an OPNsense firewall.
type firewallCaptureResult struct {
	Supported bool
	Unchanged bool
	SHA256    string
	Size      int
	Modified  time.Time
	gz        []byte
}

func decodeFirewallConfig(reply any, requestErr error, known string) (*firewallCaptureResult, error) {
	var r firewallConfigReply
	if err := decodeFirewallReply(reply, requestErr, &r); err != nil {
		return nil, err
	}
	if !r.Supported {
		return &firewallCaptureResult{}, nil
	}
	if r.Error != "" {
		msg := r.Error
		if len(msg) > firewallAgentErrorSize {
			msg = msg[:firewallAgentErrorSize]
		}
		return nil, fiber.NewError(502, "Firewall: "+strings.ToValidUTF8(msg, ""))
	}
	invalid := fiber.NewError(502, firewallInvalidReply)
	sum := strings.ToLower(r.SHA256)
	if !firewallSHA.MatchString(sum) {
		return nil, invalid
	}
	out := &firewallCaptureResult{Supported: true, SHA256: sum, Size: r.Size, Modified: r.Modified}
	if r.Unchanged {
		if known == "" || sum != known {
			return nil, invalid
		}
		out.Unchanged = true
		return out, nil
	}
	gz, err := base64.StdEncoding.DecodeString(r.DataB64)
	if err != nil || len(gz) == 0 {
		return nil, invalid
	}
	plain, err := firewallGunzip(gz)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(plain)
	if hex.EncodeToString(digest[:]) != sum || len(plain) != r.Size {
		return nil, invalid
	}
	out.gz = gz
	return out, nil
}

func firewallGunzip(gz []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, fiber.NewError(502, firewallInvalidReply)
	}
	plain, err := io.ReadAll(io.LimitReader(reader, firewallConfigMax+1))
	if err != nil {
		return nil, fiber.NewError(502, firewallInvalidReply)
	}
	if len(plain) > firewallConfigMax {
		return nil, fiber.NewError(502, "Firewall configuration exceeds 10 MiB.")
	}
	return plain, nil
}

// ---------------------------------------------------------------- storage

// firewallConfigContext binds a sealed version to its agent and content hash.
// (agent_id, sha256) is unique, so this names exactly one row; the row id is
// not part of it because the upsert only learns the id after writing.
func firewallConfigContext(agentPK int64, sum string) []byte {
	return []byte("firewallconfig\x00" + strconv.FormatInt(agentPK, 10) + "\x00" + sum)
}

// firewallSilent keeps ciphertext and wrapped keys out of SQL error logs.
func firewallSilent(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
}

// storeFirewallConfig keeps one row per (agent, hash): a config that returns
// to an earlier state moves that row to the top instead of duplicating it.
// The gzip stream is sealed first; there is no plaintext path.
func storeFirewallConfig(tx *gorm.DB, keys *attachcrypt.Keyring, agentPK int64, c *firewallCaptureResult, by string, now time.Time) (int64, bool, error) {
	keyID, wrapped, sealed, err := sealFirewallConfig(keys, agentPK, c)
	if err != nil {
		return 0, false, err
	}
	var modified *time.Time
	if !c.Modified.IsZero() {
		modified = &c.Modified
	}
	var row struct {
		ID      int64
		Created bool
	}
	if err := tx.Raw(`INSERT INTO qdt_firewall_config(agent_id, sha256, size, modified, captured_at, captured_by, key_id, wrapped_key, data) VALUES (?,?,?,?,?,?,?,?,?)
 ON CONFLICT (agent_id, sha256) DO UPDATE SET captured_at=excluded.captured_at, captured_by=excluded.captured_by, modified=excluded.modified
 RETURNING id, (xmax = 0) AS created`, agentPK, c.SHA256, c.Size, modified, now, by, keyID, wrapped, sealed).Scan(&row).Error; err != nil {
		return 0, false, err
	}
	err = tx.Exec(`DELETE FROM qdt_firewall_config WHERE agent_id=? AND id NOT IN
 (SELECT id FROM qdt_firewall_config WHERE agent_id=? ORDER BY captured_at DESC, id DESC LIMIT ?)`, agentPK, agentPK, firewallConfigKeep).Error
	return row.ID, row.Created, err
}

func sealFirewallConfig(keys *attachcrypt.Keyring, agentPK int64, c *firewallCaptureResult) (string, []byte, []byte, error) {
	if keys == nil {
		return "", nil, nil, errors.New(firewallNoKey)
	}
	var sealed bytes.Buffer
	keyID, wrapped, err := keys.Seal(&sealed, bytes.NewReader(c.gz), firewallConfigContext(agentPK, c.SHA256))
	return keyID, wrapped, sealed.Bytes(), err
}

func newestFirewallSHA(db *gorm.DB, agentPK int64) (string, error) {
	var sum string
	err := db.Raw("SELECT sha256 FROM qdt_firewall_config WHERE agent_id=? ORDER BY captured_at DESC, id DESC LIMIT 1", agentPK).Scan(&sum).Error
	return sum, err
}

// FirewallConfigBackup is the firewall-config-capture scheduled job.
// ponytail: agents are asked one after another; parallelise once there are
// more firewalls than fit into the job's 10 minutes.
func (s *Server) FirewallConfigBackup(ctx context.Context, now time.Time, dryRun bool) (map[string]any, error) {
	if !dryRun && s.CredentialKeys == nil {
		return nil, errors.New(firewallNoKey)
	}
	db := firewallSilent(s.DB.WithContext(ctx))
	var agents []struct {
		ID      int64
		AgentID string
		Known   string
	}
	if err := db.Raw(`SELECT a.id, a.agent_id, COALESCE((SELECT f.sha256 FROM qdt_firewall_config f WHERE f.agent_id=a.id
 ORDER BY f.captured_at DESC, f.id DESC LIMIT 1), '') AS known
 FROM agents_agent a WHERE a.plat='freebsd' AND a.last_seen > ? ORDER BY a.id`, now.Add(-5*time.Minute)).Scan(&agents).Error; err != nil {
		return nil, err
	}
	stats := map[string]any{"agents": len(agents), "dry_run": dryRun}
	if dryRun {
		return stats, nil
	}
	if s.NATS == nil {
		return nil, errors.New("NATS_URL is required")
	}
	stored, unchanged, unsupported, failed := 0, 0, 0, 0
	for _, a := range agents {
		if ctx.Err() != nil {
			break
		}
		reply, err := s.NATS.Request(ctx, a.AgentID, map[string]any{"func": "firewallconfig", "payload": map[string]string{"known_sha256": a.Known}}, firewallConfigTimeout)
		capture, err := decodeFirewallConfig(reply, err, a.Known)
		switch {
		case err != nil:
			failed++
		case !capture.Supported:
			unsupported++
		case capture.Unchanged:
			unchanged++
		default:
			err = db.Transaction(func(tx *gorm.DB) error {
				_, _, err := storeFirewallConfig(tx, s.CredentialKeys, a.ID, capture, "schedule", now)
				return err
			})
			if err != nil {
				failed++
			} else {
				stored++
			}
		}
	}
	stats["stored"], stats["unchanged"], stats["unsupported"], stats["failed"] = stored, unchanged, unsupported, failed
	return stats, nil
}

// ---------------------------------------------------------------- handlers

func (s *Server) firewallStatus(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if _, err := s.agentPK(c, id); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "firewallstatus"}, firewallStatusTimeout)
	st, err := decodeFirewallStatus(reply, requestErr)
	if err != nil {
		return err
	}
	return c.JSON(st)
}

// firewallConfigAgent is the gate for every config.xml route.
func (s *Server) firewallConfigAgent(c fiber.Ctx) (string, int64, error) {
	if !wazuhAdmin(principal(c)) { // superuser or superuser role, no agent/installer users
		return "", 0, errForbidden()
	}
	c.Set("Cache-Control", "no-store")
	id, err := agentID(c)
	if err != nil {
		return "", 0, err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return "", 0, err
	}
	pk, err := s.agentPK(c, id)
	return id, pk, err
}

type firewallConfigMeta struct {
	ID         int64      `json:"id"`
	SHA256     string     `json:"sha256"`
	Size       int        `json:"size"`
	Modified   *time.Time `json:"modified"`
	CapturedAt time.Time  `json:"captured_at"`
	CapturedBy string     `json:"captured_by"`
	KeyID      string     `json:"-"`
	WrappedKey []byte     `json:"-"`
	Data       []byte     `json:"-"` // sealed gzip, only loaded for one version
}

const firewallMetaColumns = "id, sha256, size, modified, captured_at, captured_by"

func (s *Server) firewallConfigs(c fiber.Ctx) error {
	_, pk, err := s.firewallConfigAgent(c)
	if err != nil {
		return err
	}
	rows := []firewallConfigMeta{}
	if err := s.DB.WithContext(c.Context()).Raw("SELECT "+firewallMetaColumns+" FROM qdt_firewall_config WHERE agent_id=? ORDER BY captured_at DESC, id DESC", pk).Scan(&rows).Error; err != nil {
		return err
	}
	return c.JSON(rows)
}

func firewallConfigID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, fiber.NewError(404, "Not found.")
	}
	return id, nil
}

// loadFirewallConfig returns the metadata and decrypted, decompressed XML of
// one version. A wrong key, tampering or a hash mismatch is a generic 500;
// the log names the row, never its content.
func (s *Server) loadFirewallConfig(db *gorm.DB, pk, id int64) (firewallConfigMeta, []byte, error) {
	var row firewallConfigMeta
	res := db.Raw("SELECT "+firewallMetaColumns+", key_id, wrapped_key, data FROM qdt_firewall_config WHERE id=? AND agent_id=?", id, pk).Scan(&row)
	if res.Error != nil {
		return row, nil, res.Error
	}
	if res.RowsAffected == 0 {
		return row, nil, fiber.NewError(404, "Not found.")
	}
	if s.CredentialKeys == nil {
		return row, nil, fiber.NewError(503, firewallNoKey)
	}
	plain, err := openFirewallConfig(s.CredentialKeys, pk, row)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Error("firewall config unreadable", "agent_pk", pk, "config_id", row.ID, "key_id", row.KeyID, "reason", err.Error())
		}
		return row, nil, fiber.NewError(500, firewallUnreadable)
	}
	return row, plain, nil
}

// openFirewallConfig decrypts, decompresses and checks size and sha256.
func openFirewallConfig(keys *attachcrypt.Keyring, pk int64, row firewallConfigMeta) ([]byte, error) {
	reader, err := keys.Open(bytes.NewReader(row.Data), row.KeyID, row.WrappedKey, firewallConfigContext(pk, row.SHA256))
	if err != nil {
		return nil, err
	}
	gz, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	plain, err := firewallGunzip(gz)
	if err != nil {
		return nil, errors.New("gzip stream invalid")
	}
	if sum := sha256.Sum256(plain); hex.EncodeToString(sum[:]) != row.SHA256 || len(plain) != row.Size {
		return nil, errors.New("sha256 or size mismatch")
	}
	return plain, nil
}

func (s *Server) firewallConfig(c fiber.Ctx) error {
	agent, pk, err := s.firewallConfigAgent(c)
	if err != nil {
		return err
	}
	id, err := firewallConfigID(c.Params("id"))
	if err != nil {
		return err
	}
	db := s.attachmentDB(c)
	meta, plain, err := s.loadFirewallConfig(db, pk, id)
	if err != nil {
		return err
	}
	if err := audit.Write(db, audit.Entry{Username: principal(c).User.Username, AgentID: &agent, ObjectType: "agent", Action: "view",
		Message: fmt.Sprintf("Firewall configuration %d (%s) read", meta.ID, meta.SHA256)}); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"meta": meta, "xml": string(plain)})
}

func (s *Server) firewallDiff(c fiber.Ctx) error {
	agent, pk, err := s.firewallConfigAgent(c)
	if err != nil {
		return err
	}
	id, err := firewallConfigID(c.Params("id"))
	if err != nil {
		return err
	}
	db := s.attachmentDB(c)
	newMeta, newXML, err := s.loadFirewallConfig(db, pk, id)
	if err != nil {
		return err
	}
	var against int64
	if raw := c.Query("against"); raw != "" {
		if against, err = firewallConfigID(raw); err != nil {
			return fiber.NewError(400, "Invalid against.")
		}
	} else {
		// Default: the version captured just before this one.
		res := db.Raw(`SELECT id FROM qdt_firewall_config WHERE agent_id=? AND (captured_at, id) < (?, ?)
 ORDER BY captured_at DESC, id DESC LIMIT 1`, pk, newMeta.CapturedAt, newMeta.ID).Scan(&against)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fiber.NewError(400, "No earlier version to compare with.")
		}
	}
	oldMeta, oldXML, err := s.loadFirewallConfig(db, pk, against)
	if err != nil {
		return err
	}
	if err := audit.Write(db, audit.Entry{Username: principal(c).User.Username, AgentID: &agent, ObjectType: "agent", Action: "view",
		Message: fmt.Sprintf("Firewall configuration diff %d..%d read", oldMeta.ID, newMeta.ID)}); err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	return c.SendString(unifiedDiff(fmt.Sprintf("config %d (%s)", oldMeta.ID, oldMeta.CapturedAt.UTC().Format(time.RFC3339)),
		fmt.Sprintf("config %d (%s)", newMeta.ID, newMeta.CapturedAt.UTC().Format(time.RFC3339)), string(oldXML), string(newXML), firewallDiffMax))
}

func (s *Server) firewallCapture(c fiber.Ctx) error {
	agent, pk, err := s.firewallConfigAgent(c)
	if err != nil {
		return err
	}
	if s.CredentialKeys == nil {
		return fiber.NewError(503, firewallNoKey)
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	db := s.attachmentDB(c)
	known, err := newestFirewallSHA(db, pk)
	if err != nil {
		return err
	}
	reply, requestErr := s.NATS.Request(c.Context(), agent, map[string]any{"func": "firewallconfig", "payload": map[string]string{"known_sha256": known}}, firewallConfigTimeout)
	capture, err := decodeFirewallConfig(reply, requestErr, known)
	if err != nil {
		return err
	}
	if !capture.Supported {
		return fiber.NewError(400, firewallNotSupported)
	}
	user := principal(c).User.Username
	var id int64
	created := false
	err = db.Transaction(func(tx *gorm.DB) error {
		if capture.Unchanged {
			return tx.Raw("SELECT id FROM qdt_firewall_config WHERE agent_id=? AND sha256=?", pk, known).Scan(&id).Error
		}
		var err error
		if id, created, err = storeFirewallConfig(tx, s.CredentialKeys, pk, capture, user, time.Now().UTC()); err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: user, AgentID: &agent, ObjectType: "agent", Action: "execution",
			Message: fmt.Sprintf("Firewall configuration captured (%s)", capture.SHA256)})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": id, "sha256": capture.SHA256, "changed": !capture.Unchanged, "created": created})
}

// firewallExport returns one version encrypted exactly like OPNsense's own
// "Encrypt this configuration file" download, restorable on the firewall
// with the given password.
func (s *Server) firewallExport(c fiber.Ctx) error {
	agent, pk, err := s.firewallConfigAgent(c)
	if err != nil {
		return err
	}
	id, err := firewallConfigID(c.Params("id"))
	if err != nil {
		return err
	}
	var in struct {
		Password string `json:"password"`
	}
	if json.Unmarshal(c.Body(), &in) != nil {
		return fiber.NewError(400, "Invalid request.")
	}
	// openssl -pass file: reads only the first line, so line breaks would silently cut the password.
	if n := utf8.RuneCountInString(in.Password); n < 12 || n > 1024 || !utf8.ValidString(in.Password) || strings.ContainsAny(in.Password, "\r\n\x00") {
		return fiber.NewError(400, "Password must be 12 to 1024 characters without line breaks.")
	}
	db := s.attachmentDB(c)
	meta, plain, err := s.loadFirewallConfig(db, pk, id)
	if err != nil {
		return err
	}
	out, err := opnsenseEncrypt(plain, in.Password)
	if err != nil {
		return err
	}
	if err := audit.Write(db, audit.Entry{Username: principal(c).User.Username, AgentID: &agent, ObjectType: "agent", Action: "view",
		Message: fmt.Sprintf("Firewall configuration %d (%s) exported encrypted", meta.ID, meta.SHA256)}); err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, "application/octet-stream")
	c.Set(fiber.HeaderContentDisposition, fmt.Sprintf(`attachment; filename="config-%s-%s.xml"`, firewallHost(plain), meta.CapturedAt.UTC().Format("20060102150405")))
	return c.Send(out)
}

// firewallHost is hostname.domain from config.xml, like OPNsense names its
// downloads, restricted to filename-safe characters.
func firewallHost(plain []byte) string {
	var cfg struct {
		Hostname string `xml:"system>hostname"`
		Domain   string `xml:"system>domain"`
	}
	_ = xml.Unmarshal(plain, &cfg)
	host := strings.Trim(cfg.Hostname+"."+cfg.Domain, ".")
	host = strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-') {
			return r
		}
		return -1
	}, host)
	if host == "" || len(host) > 200 {
		return "opnsense"
	}
	return host
}

// opnsenseEncrypt mirrors OPNsense\Backup\Base::encrypt (opnsense/core,
// src/opnsense/mvc/app/library/OPNsense/Backup/Base.php): `openssl enc -e
// -aes-256-cbc -md sha512 -pbkdf2 -iter 100000`, i.e. "Salted__", an 8-byte
// salt and AES-256-CBC with PKCS#7 padding, key and IV from
// PBKDF2-HMAC-SHA512 (48 bytes), base64 in 76-character lines between the
// BEGIN/END config.xml markers. Base::decrypt skips the Version header.
func opnsenseEncrypt(plain []byte, password string) ([]byte, error) {
	const iter = 100000
	salt := make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	dk, err := pbkdf2.Key(sha512.New, password, salt, iter, 48)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(dk[:32])
	if err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	raw := make([]byte, 16, 16+len(plain)+pad)
	copy(raw, "Salted__")
	copy(raw[8:], salt)
	raw = append(append(raw, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, dk[32:]).CryptBlocks(raw[16:], raw[16:])
	b64 := base64.StdEncoding.EncodeToString(raw)
	var out bytes.Buffer
	fmt.Fprintf(&out, "---- BEGIN config.xml ----\nVersion: QDT RMM\nCipher: AES-256-CBC\nPBKDF2: %d\nHash: SHA512\n\n", iter)
	for len(b64) > 0 { // PHP chunk_split(..., 76, "\n")
		n := min(76, len(b64))
		out.WriteString(b64[:n] + "\n")
		b64 = b64[n:]
	}
	out.WriteString("---- END config.xml ----\n")
	return out.Bytes(), nil
}

func (s *Server) firewallAction(c fiber.Ctx) error {
	p := principal(c)
	var in struct {
		Action    string `json:"action"`
		Service   string `json:"service"`
		ServiceID string `json:"service_id"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil || !firewallActions[in.Action] {
		return fiber.NewError(400, "Invalid firewall action.")
	}
	if strings.HasPrefix(in.Action, "service_") {
		if !firewallService.MatchString(in.Service) || in.ServiceID != "" && !firewallServiceID.MatchString(in.ServiceID) {
			return fiber.NewError(400, "Invalid service.")
		}
		if !p.Can("can_manage_winsvcs") { // the service permission, despite its name
			return errForbidden()
		}
	} else {
		if in.Service != "" || in.ServiceID != "" {
			return fiber.NewError(400, "Firmware actions take no service.")
		}
		if !principalSuperuser(p) {
			return errForbidden()
		}
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if _, err := s.agentPK(c, id); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	payload := map[string]string{"action": in.Action}
	if in.Service != "" {
		payload["service"] = in.Service
	}
	if in.ServiceID != "" {
		payload["service_id"] = in.ServiceID
	}
	// Audited before sending: the outcome of a timed-out firmware update is unknown.
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: p.User.Username, AgentID: &id, ObjectType: "agent", Action: "execution",
		Message: "Firewall action " + in.Action, AfterValue: payload}); err != nil {
		return err
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "firewallaction", "payload": payload}, firewallActionTimeout)
	var out firewallActionReply
	if err := decodeFirewallReply(reply, requestErr, &out); err != nil {
		return err
	}
	if out.Supported != nil && !*out.Supported {
		return fiber.NewError(400, firewallNotSupported)
	}
	out.Supported = nil
	if len(out.Output) > firewallOutputMax {
		out.Output = strings.ToValidUTF8(out.Output[len(out.Output)-firewallOutputMax:], "")
	}
	return c.JSON(out)
}

// ---------------------------------------------------------------- diff

type diffEdit struct {
	op   byte // ' ', '-', '+'
	text string
}

func diffSplit(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// diffLines is Myers' O(ND) diff after trimming the common prefix and suffix.
// Beyond firewallDiffMaxEdits differing lines the middle is shown as one
// replacement: correct, just not minimal.
func diffLines(a, b []string) []diffEdit {
	var edits []diffEdit
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		edits = append(edits, diffEdit{' ', a[pre]})
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	edits = append(edits, myers(a[pre:len(a)-suf], b[pre:len(b)-suf])...)
	for _, line := range a[len(a)-suf:] {
		edits = append(edits, diffEdit{' ', line})
	}
	return edits
}

func myers(a, b []string) []diffEdit {
	n, m := len(a), len(b)
	replace := func() []diffEdit {
		out := make([]diffEdit, 0, n+m)
		for _, line := range a {
			out = append(out, diffEdit{'-', line})
		}
		for _, line := range b {
			out = append(out, diffEdit{'+', line})
		}
		return out
	}
	if n == 0 || m == 0 {
		return replace()
	}
	maxD := min(n+m, firewallDiffMaxEdits)
	off := maxD + 1
	v := make([]int, 2*maxD+3)
	// trace[d] holds v[k] for k in [-d-1, d+1] as it was before step d.
	var trace [][]int
	found := false
	for d := 0; d <= maxD && !found; d++ {
		trace = append(trace, append([]int(nil), v[off-d-1:off+d+2]...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || k != d && v[off+k-1] < v[off+k+1] {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
	}
	if !found {
		return replace()
	}
	var rev []diffEdit
	x, y := n, m
	for d := len(trace) - 1; d >= 0; d-- {
		tv := trace[d]
		get := func(k int) int { return tv[k+d+1] }
		k := x - y
		var prevK int
		if k == -d || k != d && get(k-1) < get(k+1) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := get(prevK)
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, diffEdit{' ', a[x-1]})
			x--
			y--
		}
		if d > 0 {
			if x == prevX {
				rev = append(rev, diffEdit{'+', b[y-1]})
			} else {
				rev = append(rev, diffEdit{'-', a[x-1]})
			}
		}
		x, y = prevX, prevY
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// unifiedDiff renders hunks with three lines of context, at most limit bytes.
func unifiedDiff(fromName, toName, from, to string, limit int) string {
	const ctx = 3
	edits := diffLines(diffSplit(from), diffSplit(to))
	var out strings.Builder
	out.WriteString("--- " + fromName + "\n+++ " + toName + "\n")
	// aAt/bAt[i]: lines of a/b before edit i.
	aAt, bAt := make([]int, len(edits)+1), make([]int, len(edits)+1)
	for i, e := range edits {
		aAt[i+1], bAt[i+1] = aAt[i], bAt[i]
		if e.op != '+' {
			aAt[i+1]++
		}
		if e.op != '-' {
			bAt[i+1]++
		}
	}
	for i := 0; i < len(edits); {
		if edits[i].op == ' ' {
			i++
			continue
		}
		start := max(i-ctx, 0)
		last := i
		for j := i; j < len(edits); j++ {
			if edits[j].op != ' ' {
				last = j
			} else if j-last > 2*ctx {
				break
			}
		}
		end := min(last+ctx+1, len(edits))
		aStart, aCount := aAt[start], aAt[end]-aAt[start]
		bStart, bCount := bAt[start], bAt[end]-bAt[start]
		if aCount > 0 {
			aStart++
		}
		if bCount > 0 {
			bStart++
		}
		var hunk strings.Builder
		fmt.Fprintf(&hunk, "@@ -%d,%d +%d,%d @@\n", aStart, aCount, bStart, bCount)
		for _, e := range edits[start:end] {
			hunk.WriteByte(e.op)
			hunk.WriteString(e.text)
			hunk.WriteByte('\n')
		}
		if out.Len()+hunk.Len() > limit {
			out.WriteString("... diff truncated\n")
			break
		}
		out.WriteString(hunk.String())
		i = end
	}
	return out.String()
}

// ---------------------------------------------------------------- MCP

var mcpFirewallTools = map[string]bool{"get_firewall_status": true, "list_firewall_configs": true, "run_firewall_action": true}

func executeMCPFirewall(name string, a map[string]any, call mcpAPICall) (any, error) {
	base := "/agents/" + url.PathEscape(fmt.Sprint(a["agent_id"])) + "/firewall/"
	switch name {
	case "get_firewall_status":
		return call("GET", base+"status/", nil, nil)
	case "list_firewall_configs":
		return call("GET", base+"configs/", nil, nil)
	case "run_firewall_action":
		return call("POST", base+"actions/", nil, mcpFields(a, "action service service_id"))
	}
	return nil, fmt.Errorf("Unknown MCP firewall tool %s", name)
}
