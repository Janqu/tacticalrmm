package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"gorm.io/gorm"
)

// AttachmentStore keeps ticket attachments as encrypted objects in S3. Each object is
// encrypted in this process (internal/attachcrypt) before upload; S3 only sees ciphertext.
type AttachmentStore struct {
	Endpoint, Region, Bucket, Prefix string
	AccessKey, SecretKey             string
	PathStyle                        bool
	SSE                              string // optional x-amz-server-side-encryption on top
	Keys                             *attachcrypt.Keyring
	Client                           *http.Client
}

// LoadAttachmentStore reads QDT_ATTACHMENT_S3_* and the attachment key. It returns nil
// (attachments stay in PostgreSQL) when no S3 bucket is configured. Errors name the
// variable but never its value.
func LoadAttachmentStore(getenv func(string) string) (*AttachmentStore, error) {
	keys, err := attachcrypt.FromEnv(getenv)
	if err != nil {
		return nil, err
	}
	secret, err := attachmentEnvValue(getenv, "QDT_ATTACHMENT_S3_SECRET_KEY")
	if err != nil {
		return nil, err
	}
	s := &AttachmentStore{Endpoint: strings.TrimRight(getenv("QDT_ATTACHMENT_S3_ENDPOINT"), "/"), Region: getenv("QDT_ATTACHMENT_S3_REGION"),
		Bucket: getenv("QDT_ATTACHMENT_S3_BUCKET"), Prefix: strings.Trim(getenv("QDT_ATTACHMENT_S3_PREFIX"), "/"),
		AccessKey: getenv("QDT_ATTACHMENT_S3_ACCESS_KEY"), SecretKey: secret, SSE: getenv("QDT_ATTACHMENT_S3_SSE"), PathStyle: true, Keys: keys,
		Client: &http.Client{Timeout: 2 * time.Minute}}
	if s.Endpoint == "" && s.Bucket == "" && s.AccessKey == "" && secret == "" {
		return nil, nil
	}
	if raw := getenv("QDT_ATTACHMENT_S3_PATH_STYLE"); raw != "" {
		if s.PathStyle, err = strconv.ParseBool(raw); err != nil {
			return nil, errors.New("QDT_ATTACHMENT_S3_PATH_STYLE must be true or false")
		}
	}
	if s.Region == "" {
		s.Region = "us-east-1"
	}
	endpoint, err := url.Parse(s.Endpoint)
	switch {
	case err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" || endpoint.RawQuery != "":
		return nil, errors.New("QDT_ATTACHMENT_S3_ENDPOINT must be an http(s) URL")
	case s.Bucket == "" || s.AccessKey == "" || secret == "":
		return nil, errors.New("QDT_ATTACHMENT_S3_BUCKET, _ACCESS_KEY and _SECRET_KEY are required")
	case keys == nil:
		// Never upload customer files to S3 without our own encryption.
		return nil, errors.New("QDT_ATTACHMENT_KEY (or _FILE) is required with S3 attachment storage")
	case strings.IndexFunc(s.Prefix, func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/-", r)
	}) >= 0 || strings.Contains(s.Prefix, ".."):
		return nil, errors.New("QDT_ATTACHMENT_S3_PREFIX may only contain letters, digits, . _ - /")
	case s.SSE != "" && s.SSE != "AES256" && s.SSE != "aws:kms":
		return nil, errors.New("QDT_ATTACHMENT_S3_SSE must be AES256 or aws:kms")
	}
	return s, nil
}

func attachmentEnvValue(getenv func(string) string, name string) (string, error) {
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

// objectDir holds every attachment object; nothing in a key names a customer or a file.
func (s *AttachmentStore) objectDir() string {
	return strings.TrimLeft(path.Join(s.Prefix, "attachments")+"/", "/")
}

func (s *AttachmentStore) newObjectKey() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return s.objectDir() + hex.EncodeToString(raw), nil
}

// attachmentContext binds an object to its key and row, so neither can be swapped.
func attachmentContext(objectKey string, rowID int64) []byte {
	return []byte(objectKey + "\x00" + strconv.FormatInt(rowID, 10))
}

// Put encrypts plain and uploads it; the returned key id and wrapped data key go into the row.
func (s *AttachmentStore) Put(ctx context.Context, objectKey string, rowID int64, plain []byte) (string, []byte, error) {
	var body bytes.Buffer
	body.Grow(len(plain) + len(plain)/4096 + 64)
	keyID, wrapped, err := s.Keys.Seal(&body, bytes.NewReader(plain), attachmentContext(objectKey, rowID))
	if err != nil {
		return "", nil, err
	}
	res, err := s.do(ctx, http.MethodPut, objectKey, nil, body.Bytes())
	if err != nil {
		return "", nil, err
	}
	res.Body.Close()
	return keyID, wrapped, nil
}

// Get downloads and decrypts one object, verifying every chunk; max bounds the plaintext.
func (s *AttachmentStore) Get(ctx context.Context, objectKey string, rowID int64, keyID string, wrapped []byte, max int64) ([]byte, error) {
	res, err := s.do(ctx, http.MethodGet, objectKey, nil, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	plain, err := s.Keys.Open(res.Body, keyID, wrapped, attachmentContext(objectKey, rowID))
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(plain, max+1))
	if err == nil && int64(len(data)) > max {
		err = errors.New("attachment object larger than allowed")
	}
	return data, err
}

// Delete removes an object; a missing object counts as deleted.
func (s *AttachmentStore) Delete(ctx context.Context, objectKey string) error {
	res, err := s.do(ctx, http.MethodDelete, objectKey, nil, nil)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

type attachmentObject struct {
	Key          string    `xml:"Key"`
	LastModified time.Time `xml:"LastModified"`
}

// List returns one page (up to 1000) of objects below the attachment directory.
func (s *AttachmentStore) List(ctx context.Context, token string) ([]attachmentObject, string, error) {
	return s.listDir(ctx, s.objectDir(), token)
}

// listDir returns one page (up to 1000) of objects below dir.
func (s *AttachmentStore) listDir(ctx context.Context, dir, token string) ([]attachmentObject, string, error) {
	query := url.Values{"list-type": {"2"}, "prefix": {dir}, "max-keys": {"1000"}}
	if token != "" {
		query.Set("continuation-token", token)
	}
	res, err := s.do(ctx, http.MethodGet, "", query, nil)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	var page struct {
		Contents    []attachmentObject `xml:"Contents"`
		IsTruncated bool               `xml:"IsTruncated"`
		Next        string             `xml:"NextContinuationToken"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&page); err != nil {
		return nil, "", errors.New("attachment S3 list: invalid response")
	}
	if !page.IsTruncated {
		page.Next = ""
	}
	return page.Contents, page.Next, nil
}

// do sends one SigV4-signed request; non-2xx answers become errors without the body
// (S3 error bodies can echo request details). 404 on DELETE is success.
func (s *AttachmentStore) do(ctx context.Context, method, key string, query url.Values, body []byte) (*http.Response, error) {
	return s.doWith(ctx, method, key, query, body, nil)
}

// doWith is do with extra unsigned request headers (Range).
func (s *AttachmentStore) doWith(ctx context.Context, method, key string, query url.Values, body []byte, extra map[string]string) (*http.Response, error) {
	endpoint, err := url.Parse(s.Endpoint)
	if err != nil {
		return nil, errors.New("invalid attachment S3 endpoint")
	}
	// Keys only contain [A-Za-z0-9._/-] (prefix validated, random hex), so no escaping is needed.
	if s.PathStyle {
		endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/" + s.Bucket + "/" + key
	} else {
		endpoint.Host = s.Bucket + "." + endpoint.Host
		endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/" + key
	}
	// SigV4 wants the query sorted and %20-encoded.
	endpoint.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	now := time.Now().UTC()
	payloadHash := sha256Hex(body)
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	headers := map[string]string{"x-amz-content-sha256": payloadHash, "x-amz-date": now.Format("20060102T150405Z")}
	for name, value := range extra {
		req.Header.Set(name, value)
	}
	// SSE is requested when an object (or a multipart upload) is created, never per part.
	if creates := (method == http.MethodPut && !query.Has("partNumber")) || (method == http.MethodPost && query.Has("uploads")); creates || method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
		if s.SSE != "" && creates {
			headers["x-amz-server-side-encryption"] = s.SSE
		}
	}
	names := []string{"host"}
	for name, value := range headers {
		req.Header.Set(name, value)
		names = append(names, name)
	}
	sort.Strings(names)
	var canonicalHeaders strings.Builder
	for _, name := range names {
		value := headers[name]
		if name == "host" {
			value = req.URL.Host
		}
		canonicalHeaders.WriteString(name + ":" + value + "\n")
	}
	signed := strings.Join(names, ";")
	date := now.Format("20060102")
	scope := date + "/" + s.Region + "/s3/aws4_request"
	canonical := strings.Join([]string{method, req.URL.EscapedPath(), req.URL.RawQuery, canonicalHeaders.String(), signed, payloadHash}, "\n")
	toSign := "AWS4-HMAC-SHA256\n" + headers["x-amz-date"] + "\n" + scope + "\n" + sha256Hex([]byte(canonical))
	signature := hex.EncodeToString(hmacSHA256(signingKey(s.SecretKey, date, s.Region), []byte(toSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.AccessKey+"/"+scope+", SignedHeaders="+signed+", Signature="+signature)
	res, err := s.Client.Do(req)
	if err != nil {
		return nil, errors.New("attachment S3 " + method + " failed: connection error")
	}
	if res.StatusCode/100 == 2 || (method == http.MethodDelete && res.StatusCode == http.StatusNotFound) {
		return res, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
	return nil, fmt.Errorf("attachment S3 %s failed: %s", method, res.Status)
}

// attachmentOrphanGrace protects objects whose row is being written (upload or move).
const attachmentOrphanGrace = time.Hour

func (s *AttachmentStore) ownsKey(key string) bool {
	rest, ok := strings.CutPrefix(key, s.objectDir())
	if !ok || len(rest) != 32 {
		return false
	}
	_, err := hex.DecodeString(rest)
	return err == nil
}

// sweepAttachmentObjects removes reservations stuck in 'uploading' and objects no row
// references (ticket deleted by cascade, crash after upload). Only keys of our own form
// below the configured prefix are touched, and only after the grace period.
func (s *Server) sweepAttachmentObjects(ctx context.Context) error {
	store, cutoff := s.Attachments, time.Now().Add(-attachmentOrphanGrace)
	var stale []portalScreenshotFile
	if err := s.DB.WithContext(ctx).Table(portalScreenshotTable).Select("id,object_key").Where("storage='uploading' AND created_at<?", cutoff).Limit(500).Find(&stale).Error; err != nil {
		return err
	}
	for _, file := range stale {
		if err := store.Delete(ctx, *file.ObjectKey); err != nil {
			return err
		}
		if err := s.DB.WithContext(ctx).Table(portalScreenshotTable).Where("id=? AND storage='uploading'", file.ID).Delete(&portalScreenshotFile{}).Error; err != nil {
			return err
		}
	}
	for token := ""; ; {
		objects, next, err := store.List(ctx, token)
		if err != nil {
			return err
		}
		candidates := []string{}
		for _, object := range objects {
			if store.ownsKey(object.Key) && object.LastModified.Before(cutoff) {
				candidates = append(candidates, object.Key)
			}
		}
		if len(candidates) > 0 {
			var known []string
			if err := s.DB.WithContext(ctx).Table(portalScreenshotTable).Where("object_key IN ?", candidates).Pluck("object_key", &known).Error; err != nil {
				return err
			}
			referenced := map[string]bool{}
			for _, key := range known {
				referenced[key] = true
			}
			for _, key := range candidates {
				if !referenced[key] {
					if err := store.Delete(ctx, key); err != nil {
						return err
					}
				}
			}
		}
		if next == "" {
			return nil
		}
		token = next
	}
}

// MoveAttachmentsToS3 moves attachments stored in PostgreSQL to encrypted S3 objects, one
// row per transaction, so it can be stopped and restarted at any time. Infected files stay
// in PostgreSQL (they are never uploaded). limit 0 means all; dryRun only reports.
func (s *Server) MoveAttachmentsToS3(ctx context.Context, dryRun bool, limit int, out io.Writer) error {
	if s.Attachments == nil {
		return errors.New("S3 attachment storage is not configured (QDT_ATTACHMENT_S3_*, QDT_ATTACHMENT_KEY)")
	}
	var total struct{ Count, Bytes, Infected int64 }
	if err := s.DB.WithContext(ctx).Table(portalScreenshotTable).Where("storage='db'").
		Select("count(*) FILTER (WHERE scan_status<>'infected') AS count, coalesce(sum(octet_length(data)) FILTER (WHERE scan_status<>'infected'),0) AS bytes, count(*) FILTER (WHERE scan_status='infected') AS infected").
		Scan(&total).Error; err != nil {
		return err
	}
	fmt.Fprintf(out, "%d attachments (%d bytes) to move, %d infected stay in PostgreSQL\n", total.Count, total.Bytes, total.Infected)
	if dryRun {
		return nil
	}
	moved, last := 0, int64(0)
	for limit == 0 || moved < limit {
		if err := ctx.Err(); err != nil {
			return err
		}
		var file portalScreenshotFile
		err := s.DB.WithContext(ctx).Table(portalScreenshotTable).Select("id,data").Where("storage='db' AND scan_status<>'infected' AND id>?", last).Order("id").Take(&file).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			break
		}
		if err != nil {
			return err
		}
		last = file.ID
		key, err := s.Attachments.newObjectKey()
		if err != nil {
			return err
		}
		keyID, wrapped, err := s.Attachments.Put(ctx, key, file.ID, file.Data)
		if err != nil {
			return fmt.Errorf("attachment %d: %w", file.ID, err)
		}
		result := s.DB.WithContext(ctx).Table(portalScreenshotTable).Where("id=? AND storage='db'", file.ID).
			Updates(map[string]any{"storage": "s3", "object_key": key, "key_id": keyID, "enc_key": wrapped, "size": len(file.Data), "data": nil})
		if result.Error != nil || result.RowsAffected != 1 {
			_ = s.Attachments.Delete(context.WithoutCancel(ctx), key)
			if result.Error != nil {
				return result.Error
			}
			continue // deleted or moved meanwhile
		}
		moved++
		if moved%50 == 0 {
			fmt.Fprintf(out, "%d moved (last id %d)\n", moved, file.ID)
		}
	}
	fmt.Fprintf(out, "%d moved. Run VACUUM (FULL) go_service_portal_screenshot in a quiet minute to return the space.\n", moved)
	return nil
}
