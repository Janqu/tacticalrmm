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
	"path"
	"strconv"
	"strings"

	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
)

// Documentation media objects live in their own directory so the ticket attachment
// janitor (which only knows the attachment table) never sees them, and vice versa.
func (s *AttachmentStore) mediaDir() string {
	return strings.TrimLeft(path.Join(s.Prefix, "docmedia")+"/", "/")
}

func (s *AttachmentStore) newMediaKey() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return s.mediaDir() + hex.EncodeToString(raw), nil
}

func (s *AttachmentStore) ownsMediaKey(key string) bool {
	rest, ok := strings.CutPrefix(key, s.mediaDir())
	if !ok || len(rest) != 32 {
		return false
	}
	_, err := hex.DecodeString(rest)
	return err == nil
}

// mediaContext binds a media object to its key and row; "docmedia" separates it from attachments.
func mediaContext(objectKey string, rowID int64) []byte {
	return []byte("docmedia\x00" + objectKey + "\x00" + strconv.FormatInt(rowID, 10))
}

// s3Error is the body S3 may send even with status 200 (CompleteMultipartUpload).
type s3Error struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
}

// CreateMultipart starts a multipart upload and returns its upload id.
func (s *AttachmentStore) CreateMultipart(ctx context.Context, key string) (string, error) {
	res, err := s.do(ctx, http.MethodPost, key, url.Values{"uploads": {""}}, nil)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		UploadID string `xml:"UploadId"`
	}
	if xml.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out) != nil || out.UploadID == "" || len(out.UploadID) > 1024 {
		return "", errors.New("attachment S3 multipart: invalid response")
	}
	return out.UploadID, nil
}

// UploadPart sends one part (1-based) and returns the ETag S3 assigned to it.
func (s *AttachmentStore) UploadPart(ctx context.Context, key, uploadID string, part int, body []byte) (string, error) {
	res, err := s.do(ctx, http.MethodPut, key, url.Values{"partNumber": {strconv.Itoa(part)}, "uploadId": {uploadID}}, body)
	if err != nil {
		return "", err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
	etag := res.Header.Get("ETag")
	if etag == "" || len(etag) > 200 || strings.ContainsAny(etag, "<>&\r\n") {
		return "", errors.New("attachment S3 part upload: missing ETag")
	}
	return etag, nil
}

// CompleteMultipart assembles the parts in order.
func (s *AttachmentStore) CompleteMultipart(ctx context.Context, key, uploadID string, etags []string) error {
	var body bytes.Buffer
	body.WriteString("<CompleteMultipartUpload>")
	for i, etag := range etags {
		fmt.Fprintf(&body, "<Part><PartNumber>%d</PartNumber><ETag>", i+1)
		_ = xml.EscapeText(&body, []byte(etag))
		body.WriteString("</ETag></Part>")
	}
	body.WriteString("</CompleteMultipartUpload>")
	res, err := s.do(ctx, http.MethodPost, key, url.Values{"uploadId": {uploadID}}, body.Bytes())
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var failure s3Error
	if xml.Unmarshal(data, &failure) == nil && failure.Code != "" {
		return errors.New("attachment S3 complete failed: " + failure.Code)
	}
	return nil
}

// AbortMultipart discards an unfinished upload; a missing upload counts as aborted.
func (s *AttachmentStore) AbortMultipart(ctx context.Context, key, uploadID string) error {
	res, err := s.do(ctx, http.MethodDelete, key, url.Values{"uploadId": {uploadID}}, nil)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

// GetRange downloads the ciphertext bytes [start, end] (inclusive).
func (s *AttachmentStore) GetRange(ctx context.Context, key string, start, end int64) ([]byte, error) {
	res, err := s.doWith(ctx, http.MethodGet, key, nil, nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", start, end)})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	want := end - start + 1
	if res.StatusCode != http.StatusPartialContent && !(res.StatusCode == http.StatusOK && start == 0) {
		return nil, errors.New("attachment S3 range not honoured")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, want+1))
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusOK && int64(len(data)) > want {
		data = data[:want] // whole object returned; keep the requested prefix
	}
	if int64(len(data)) != want {
		return nil, attachcrypt.ErrAuth // truncated object
	}
	return data, nil
}

// readMedia decrypts the plaintext bytes [start, end] (inclusive) of a media object,
// fetching and verifying only the 64 KiB chunks that cover the range.
func (s *AttachmentStore) readMedia(ctx context.Context, m articleMedia, start, end int64) ([]byte, error) {
	st, err := s.Keys.ResumeStream(m.KeyID, m.EncKey, m.EncHeader, mediaContext(m.ObjectKey, m.ID), m.Size)
	if err != nil {
		return nil, err
	}
	cStart, cEnd, first, err := st.CipherRange(start, end)
	if err != nil {
		return nil, err
	}
	ciphertext, err := s.GetRange(ctx, m.ObjectKey, cStart, cEnd)
	if err != nil {
		return nil, err
	}
	plain, err := st.OpenChunks(make([]byte, 0, cEnd-cStart+1), first, ciphertext)
	if err != nil {
		return nil, err
	}
	offset := start - first*attachcrypt.ChunkSize
	return plain[offset : offset+end-start+1], nil
}
