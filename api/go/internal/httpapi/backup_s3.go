package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BackupS3Config struct {
	Endpoint  string
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	Prefix    string
	// trusted marks the operator's environment config; only it may name this host.
	trusted bool
}

// Endpoints entered in the UI may sit on the LAN (MinIO), never on this host or a cloud metadata address.
var (
	backupS3Client        = backupS3HTTPClient(false)
	backupS3TrustedClient = backupS3HTTPClient(true)
)

func backupS3HTTPClient(trusted bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if !trusted {
		transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: backupS3DialControl}).DialContext
	}
	// One object is at most 10 MiB.
	return &http.Client{Transport: transport, Timeout: 5 * time.Minute}
}

var backupS3MetadataV6 = netip.MustParseAddr("fd00:ec2::254")

// backupS3BlockedAddr is swapped in tests that target httptest servers.
var backupS3BlockedAddr = func(addr netip.Addr) bool {
	return addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() || addr == backupS3MetadataV6
}

func backupS3DialControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if addr, err := netip.ParseAddr(host); err != nil || backupS3BlockedAddr(addr.Unmap().WithZone("")) {
		return fmt.Errorf("backup S3 endpoint address %s is not allowed", host)
	}
	return nil
}

// backupS3Failed keeps S3 and network details in the log, out of the browser.
func (s *Server) backupS3Failed(err error) error {
	if s.Logger != nil {
		s.Logger.Warn("Backup S3 test failed", "error", err)
	}
	return fiber.NewError(502, "S3-Speicher nicht erreichbar oder Zugangsdaten abgelehnt; Details im Server-Protokoll.")
}

type backupStorage struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	Enabled      bool      `json:"enabled"`
	Endpoint     string    `json:"endpoint"`
	Region       string    `json:"region"`
	Bucket       string    `json:"bucket"`
	AccessKey    string    `json:"access_key"`
	Prefix       string    `json:"prefix"`
	SecretKeySet bool      `json:"secret_key_set" gorm:"-"`
	Version      int       `json:"version"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	SecretKey    string    `json:"-"`
}

func (c BackupS3Config) Enabled() bool {
	return c.Endpoint != "" || c.Bucket != "" || c.AccessKey != "" || c.SecretKey != ""
}

func (c BackupS3Config) Valid() bool {
	return c.Endpoint != "" && c.Region != "" && c.Bucket != "" && c.AccessKey != "" && c.SecretKey != ""
}

func (c BackupS3Config) objectKey(parts ...string) string {
	all := []string{}
	if c.Prefix != "" {
		all = append(all, c.Prefix)
	}
	all = append(all, parts...)
	return strings.TrimLeft(path.Join(all...), "/")
}

func (s *Server) backupS3Put(ctx context.Context, key string, body []byte) error {
	cfg, err := s.backupS3ConfigForKey(ctx, key)
	if err != nil {
		return err
	}
	if cfg == nil || !cfg.Valid() {
		return nil
	}
	return cfg.put(ctx, cfg.objectKey(key), body)
}

// backupS3PutNew writes key unless an object already exists there; an existing one stays untouched.
// Without S3 the database alone holds objects, so the write counts as new.
func (s *Server) backupS3PutNew(ctx context.Context, key string, body []byte) (bool, error) {
	cfg, err := s.backupS3ConfigForKey(ctx, key)
	if err != nil {
		return false, err
	}
	if cfg == nil || !cfg.Valid() {
		return true, nil
	}
	return cfg.putNew(ctx, cfg.objectKey(key), body)
}

func (s *Server) backupS3Delete(ctx context.Context, key string) error {
	cfg, err := s.backupS3ConfigForKey(ctx, key)
	if err != nil {
		return err
	}
	if cfg == nil || !cfg.Valid() {
		return nil
	}
	return cfg.delete(ctx, cfg.objectKey(key))
}

func (s *Server) backupS3Get(ctx context.Context, key string) ([]byte, error) {
	cfg, err := s.backupS3ConfigForKey(ctx, key)
	if err != nil {
		return nil, err
	}
	if cfg == nil || !cfg.Valid() {
		return nil, gorm.ErrRecordNotFound
	}
	return cfg.get(ctx, cfg.objectKey(key))
}

func (s *Server) backupS3Exists(ctx context.Context, key string) (bool, error) {
	cfg, err := s.backupS3ConfigForKey(ctx, key)
	if err != nil {
		return false, err
	}
	if cfg == nil || !cfg.Valid() {
		return false, nil
	}
	return cfg.exists(ctx, cfg.objectKey(key))
}

func (s *Server) backupS3Key(parts ...string) string {
	return path.Join(parts...)
}

func (s *Server) backupS3ConfigForKey(ctx context.Context, key string) (*BackupS3Config, error) {
	repoID := backupRepoFromS3Key(key)
	if repoID == "" {
		return s.backupS3Config(ctx)
	}
	var row struct {
		StorageID *int64
		Enabled   bool
		Endpoint  string
		Region    string
		Bucket    string
		AccessKey string
		SecretKey string
		Prefix    string
	}
	err := s.DB.WithContext(ctx).Table("qdt_backup_profile p").
		Select("p.storage_id, s.*").
		Joins("LEFT JOIN qdt_backup_storage s ON s.id = p.storage_id").
		Where("p.repo_id = ?", repoID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return s.backupS3Config(ctx)
	}
	if err != nil {
		return nil, err
	}
	if row.StorageID == nil {
		return s.backupS3Config(ctx)
	}
	if !row.Enabled {
		return nil, errors.New("backup storage target is disabled")
	}
	cfg := BackupS3Config{
		Endpoint:  row.Endpoint,
		Region:    row.Region,
		Bucket:    row.Bucket,
		AccessKey: row.AccessKey,
		SecretKey: row.SecretKey,
		Prefix:    row.Prefix,
	}
	return &cfg, nil
}

func backupRepoFromS3Key(key string) string {
	parts := strings.Split(strings.Trim(key, "/"), "/")
	if len(parts) >= 2 && parts[0] == "repos" {
		return parts[1]
	}
	return ""
}

func backupStorageConfig(storage backupStorage) BackupS3Config {
	return BackupS3Config{
		Endpoint:  storage.Endpoint,
		Region:    storage.Region,
		Bucket:    storage.Bucket,
		AccessKey: storage.AccessKey,
		SecretKey: storage.SecretKey,
		Prefix:    storage.Prefix,
	}
}

func (c BackupS3Config) put(ctx context.Context, key string, body []byte) error {
	return c.do(ctx, http.MethodPut, key, body)
}

func (c BackupS3Config) putNew(ctx context.Context, key string, body []byte) (bool, error) {
	req, err := c.signedRequest(ctx, http.MethodPut, key, body, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("If-None-Match", "*")
	resp, err := c.client().Do(req)
	if err != nil {
		return false, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	switch {
	case resp.StatusCode/100 == 2:
		return true, nil
	case resp.StatusCode == http.StatusPreconditionFailed || resp.StatusCode == http.StatusConflict:
		return false, nil
	case resp.StatusCode == http.StatusNotImplemented:
		// Storage without conditional writes: check first. A race needs two writers of one new key.
		exists, err := c.exists(ctx, key)
		if err != nil || exists {
			return false, err
		}
		return true, c.put(ctx, key, body)
	}
	return false, fmt.Errorf("backup S3 PUT failed: %s", resp.Status)
}

func (c BackupS3Config) client() *http.Client {
	if c.trusted {
		return backupS3TrustedClient
	}
	return backupS3Client
}

func (c BackupS3Config) delete(ctx context.Context, key string) error {
	return c.do(ctx, http.MethodDelete, key, nil)
}

func (c BackupS3Config) get(ctx context.Context, key string) ([]byte, error) {
	return c.doRead(ctx, http.MethodGet, key)
}

func (c BackupS3Config) exists(ctx context.Context, key string) (bool, error) {
	resp, err := c.request(ctx, http.MethodHead, key, nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode/100 != 2 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return false, fmt.Errorf("backup S3 HEAD failed: %s", resp.Status)
	}
	return true, nil
}

func (c BackupS3Config) do(ctx context.Context, method, key string, body []byte) error {
	resp, err := c.request(ctx, method, key, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("backup S3 %s failed: %s", method, resp.Status)
	}
	return nil
}

func (c BackupS3Config) doRead(ctx context.Context, method, key string) ([]byte, error) {
	resp, err := c.request(ctx, method, key, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, gorm.ErrRecordNotFound
	}
	if resp.StatusCode/100 != 2 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("backup S3 %s failed: %s", method, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, backupMaxObjectBytes+1))
}

func (c BackupS3Config) request(ctx context.Context, method, key string, body []byte) (*http.Response, error) {
	return c.requestQuery(ctx, method, key, body, nil)
}

func (c BackupS3Config) requestQuery(ctx context.Context, method, key string, body []byte, query url.Values) (*http.Response, error) {
	req, err := c.signedRequest(ctx, method, key, body, query)
	if err != nil {
		return nil, err
	}
	return c.client().Do(req)
}

func (c BackupS3Config) signedRequest(ctx context.Context, method, key string, body []byte, query url.Values) (*http.Request, error) {
	endpoint, err := url.Parse(strings.TrimRight(c.Endpoint, "/"))
	if err != nil || endpoint.Scheme == "" || endpoint.Host == "" {
		return nil, errors.New("invalid backup S3 endpoint")
	}
	escapedKey := strings.ReplaceAll(url.PathEscape(key), "%2F", "/")
	if query != nil {
		endpoint.RawQuery = query.Encode()
	}
	endpoint.Path = path.Join(endpoint.Path, c.Bucket, escapedKey)
	if !strings.HasPrefix(endpoint.Path, "/") {
		endpoint.Path = "/" + endpoint.Path
	}
	now := time.Now().UTC()
	payloadHash := sha256Hex(body)
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	req.Header.Set("Authorization", c.authorization(req, now, payloadHash))
	return req, nil
}

func (c BackupS3Config) authorization(req *http.Request, now time.Time, payloadHash string) string {
	date := now.Format("20060102")
	scope := date + "/" + c.Region + "/s3/aws4_request"
	canonicalHeaders := "host:" + req.URL.Host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + req.Header.Get("X-Amz-Date") + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		req.Header.Get("X-Amz-Date"),
		scope,
		sha256Hex([]byte(canonical)),
	}, "\n")
	signature := hex.EncodeToString(hmacSHA256(signingKey(c.SecretKey, date, c.Region), []byte(stringToSign)))
	return "AWS4-HMAC-SHA256 Credential=" + c.AccessKey + "/" + scope + ", SignedHeaders=" + signedHeaders + ", Signature=" + signature
}

func signingKey(secret, date, region string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), []byte(date))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte("s3"))
	return hmacSHA256(kService, []byte("aws4_request"))
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

const backupS3ManagedKey = "qdt_backup_s3_managed"

var backupS3KVNames = map[string]string{
	"endpoint":   "qdt_backup_s3_endpoint",
	"region":     "qdt_backup_s3_region",
	"bucket":     "qdt_backup_s3_bucket",
	"access_key": "qdt_backup_s3_access_key",
	"secret_key": "qdt_backup_s3_secret_key",
	"prefix":     "qdt_backup_s3_prefix",
}

func (s *Server) backupS3Config(ctx context.Context) (*BackupS3Config, error) {
	cfg, managed, err := s.backupS3StoredConfig(ctx)
	if err != nil {
		return nil, err
	}
	if managed {
		return cfg, nil
	}
	if s.BackupS3 == nil {
		return nil, nil
	}
	trusted := *s.BackupS3
	trusted.trusted = true
	return &trusted, nil
}

func (s *Server) backupS3StoredConfig(ctx context.Context) (*BackupS3Config, bool, error) {
	keys := []string{backupS3ManagedKey}
	for _, name := range backupS3KVNames {
		keys = append(keys, name)
	}
	var rows []struct {
		Name  string
		Value string
	}
	if err := s.DB.WithContext(ctx).Table("core_globalkvstore").Select("name,value").Where("name IN ?", keys).Find(&rows).Error; err != nil {
		return nil, false, err
	}
	values := map[string]string{}
	managed := false
	for _, row := range rows {
		if row.Name == backupS3ManagedKey && row.Value == "1" {
			managed = true
		}
		values[row.Name] = row.Value
	}
	return &BackupS3Config{
		Endpoint:  values[backupS3KVNames["endpoint"]],
		Region:    values[backupS3KVNames["region"]],
		Bucket:    values[backupS3KVNames["bucket"]],
		AccessKey: values[backupS3KVNames["access_key"]],
		SecretKey: values[backupS3KVNames["secret_key"]],
		Prefix:    values[backupS3KVNames["prefix"]],
	}, managed, nil
}

func (s *Server) backupS3Settings(c fiber.Ctx) error {
	cfg, managed, err := s.backupS3StoredConfig(c.Context())
	if err != nil {
		return err
	}
	if !managed && s.BackupS3 != nil {
		cfg = s.BackupS3
	}
	return c.JSON(map[string]any{
		"endpoint":       cfg.Endpoint,
		"region":         cfg.Region,
		"bucket":         cfg.Bucket,
		"access_key":     cfg.AccessKey,
		"prefix":         cfg.Prefix,
		"secret_key_set": cfg.SecretKey != "",
		"enabled":        cfg.Valid(),
		"managed":        managed,
	})
}

func backupS3SettingsValues(input map[string]json.RawMessage, currentSecret string) (map[string]string, validationError) {
	values, problems := map[string]string{}, validationError{}
	for _, field := range []string{"endpoint", "region", "bucket", "access_key", "secret_key", "prefix"} {
		raw, ok := input[field]
		if !ok {
			continue
		}
		value, errs := charField(raw, 1000, false, true)
		if len(errs) > 0 {
			problems[field] = errs
			continue
		}
		values[field] = *value
	}
	if secret, ok := values["secret_key"]; ok && secret == "" && currentSecret != "" {
		values["secret_key"] = currentSecret
	}
	if endpoint := values["endpoint"]; endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			problems["endpoint"] = []string{"Endpoint muss eine vollständige URL sein."}
		}
	}
	return values, problems
}

func (s *Server) backupS3SettingsUpdate(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	current, _, err := s.backupS3StoredConfig(c.Context())
	if err != nil {
		return err
	}
	values, problems := backupS3SettingsValues(input, current.SecretKey)
	if len(problems) > 0 {
		return problems
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := backupS3SaveKV(tx, backupS3ManagedKey, "1"); err != nil {
			return err
		}
		for field, name := range backupS3KVNames {
			if value, ok := values[field]; ok {
				if err := backupS3SaveKV(tx, name, value); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.backupS3Settings(c)
}

func (s *Server) backupS3SettingsTest(c fiber.Ctx) error {
	cfg, err := s.backupS3Config(c.Context())
	if err != nil {
		return err
	}
	current, _, err := s.backupS3StoredConfig(c.Context())
	if err != nil {
		return err
	}
	if len(c.Body()) > 0 {
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		currentSecret := current.SecretKey
		if currentSecret == "" && cfg != nil {
			currentSecret = cfg.SecretKey
		}
		values, problems := backupS3SettingsValues(input, currentSecret)
		if len(problems) > 0 {
			return problems
		}
		draft := BackupS3Config{}
		if cfg != nil {
			draft = *cfg
		}
		if value, ok := values["endpoint"]; ok && value != draft.Endpoint {
			draft.Endpoint, draft.trusted = value, false
		}
		if value, ok := values["region"]; ok {
			draft.Region = value
		}
		if value, ok := values["bucket"]; ok {
			draft.Bucket = value
		}
		if value, ok := values["access_key"]; ok {
			draft.AccessKey = value
		}
		if value, ok := values["secret_key"]; ok {
			draft.SecretKey = value
		}
		if value, ok := values["prefix"]; ok {
			draft.Prefix = value
		}
		cfg = &draft
	}
	if cfg == nil || !cfg.Valid() {
		return fiber.NewError(400, "Backup S3 ist nicht vollständig konfiguriert.")
	}
	key := cfg.objectKey("_health", "test-"+time.Now().UTC().Format("20060102T150405Z")+".txt")
	ctx, cancel := context.WithTimeout(c.Context(), 30*time.Second)
	defer cancel()
	if err := cfg.put(ctx, key, []byte("qdt-backup-s3-test\n")); err != nil {
		return s.backupS3Failed(err)
	}
	_ = cfg.delete(context.WithoutCancel(c.Context()), key)
	return c.JSON(map[string]any{"ok": true})
}

func (s *Server) backupStorages(c fiber.Ctx) error {
	var rows []backupStorage
	if err := s.DB.WithContext(c.Context()).Table("qdt_backup_storage").Order("name, id").Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		rows[i].SecretKeySet = rows[i].SecretKey != ""
		rows[i].SecretKey = ""
	}
	return c.JSON(rows)
}

func backupStorageValues(input map[string]json.RawMessage, currentSecret string, full bool) (map[string]any, validationError) {
	values := map[string]any{}
	problems := validationError{}
	if raw, ok := input["name"]; ok {
		name, errs := charField(raw, 120, false, false)
		if len(errs) > 0 {
			problems["name"] = errs
		} else {
			values["name"] = *name
		}
	} else if full {
		problems["name"] = []string{"This field is required."}
	}
	if raw, ok := input["enabled"]; ok {
		enabled, errs := booleanField(raw)
		if len(errs) > 0 {
			problems["enabled"] = errs
		} else {
			values["enabled"] = enabled
		}
	}
	for _, field := range []string{"endpoint", "region", "bucket", "access_key", "secret_key", "prefix"} {
		raw, ok := input[field]
		if !ok {
			if full && field != "prefix" {
				problems[field] = []string{"This field is required."}
			}
			continue
		}
		value, errs := charField(raw, 1000, false, true)
		if len(errs) > 0 {
			problems[field] = errs
			continue
		}
		if field != "prefix" && *value == "" && (field != "secret_key" || currentSecret == "") {
			problems[field] = []string{"This field may not be blank."}
			continue
		}
		if field == "secret_key" && *value == "" && currentSecret != "" {
			values[field] = currentSecret
		} else {
			values[field] = *value
		}
	}
	if endpoint, ok := values["endpoint"].(string); ok && endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			problems["endpoint"] = []string{"Endpoint muss eine vollständige URL sein."}
		}
	}
	return values, problems
}

func (s *Server) backupWriteStorage(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	id := int64(0)
	if c.Method() != fiber.MethodPost {
		id, err = identifier(c)
		if err != nil {
			return err
		}
	}
	var output backupStorage
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var current backupStorage
		if id != 0 {
			err := tx.Table("qdt_backup_storage").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&current).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "No BackupStorage matches the given query.")
			}
			if err != nil {
				return err
			}
		}
		values, problems := backupStorageValues(input, current.SecretKey, c.Method() != fiber.MethodPatch)
		if len(problems) > 0 {
			return problems
		}
		if id == 0 {
			if _, ok := values["enabled"]; !ok {
				values["enabled"] = true
			}
			if err := tx.Table("qdt_backup_storage").Create(values).Error; err != nil {
				return err
			}
			return tx.Table("qdt_backup_storage").Order("id DESC").Take(&output).Error
		}
		values["version"] = gorm.Expr("version + 1")
		values["updated_at"] = time.Now().UTC()
		if err := tx.Table("qdt_backup_storage").Where("id = ?", id).Updates(values).Error; err != nil {
			return err
		}
		return tx.Table("qdt_backup_storage").Where("id = ?", id).Take(&output).Error
	})
	if err != nil {
		return err
	}
	output.SecretKeySet = output.SecretKey != ""
	output.SecretKey = ""
	status := 200
	if c.Method() == fiber.MethodPost {
		status = 201
	}
	return c.Status(status).JSON(output)
}

func (s *Server) backupDeleteStorage(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("qdt_backup_profile").Where("storage_id = ?", id).Update("storage_id", nil).Error; err != nil {
			return err
		}
		result := tx.Table("qdt_backup_storage").Where("id = ?", id).Delete(map[string]any{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fiber.NewError(404, "No BackupStorage matches the given query.")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON("ok")
}

func (s *Server) backupStorageTest(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	values, problems := backupStorageValues(input, "", true)
	if len(problems) > 0 {
		return problems
	}
	cfg := BackupS3Config{
		Endpoint:  values["endpoint"].(string),
		Region:    values["region"].(string),
		Bucket:    values["bucket"].(string),
		AccessKey: values["access_key"].(string),
		SecretKey: values["secret_key"].(string),
	}
	if prefix, ok := values["prefix"].(string); ok {
		cfg.Prefix = prefix
	}
	key := cfg.objectKey("_health", "test-"+time.Now().UTC().Format("20060102T150405Z")+".txt")
	ctx, cancel := context.WithTimeout(c.Context(), 30*time.Second)
	defer cancel()
	if err := cfg.put(ctx, key, []byte("qdt-backup-s3-test\n")); err != nil {
		return s.backupS3Failed(err)
	}
	_ = cfg.delete(context.WithoutCancel(c.Context()), key)
	return c.JSON(map[string]any{"ok": true})
}

func backupS3SaveKV(tx *gorm.DB, name, value string) error {
	now := time.Now().UTC()
	result := tx.Table("core_globalkvstore").Where("name = ?", name).Updates(map[string]any{"value": value, "modified_time": now})
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	return tx.Table("core_globalkvstore").Clauses(clause.OnConflict{DoNothing: true}).Create(map[string]any{"name": name, "value": value, "created_time": now, "modified_time": now}).Error
}
