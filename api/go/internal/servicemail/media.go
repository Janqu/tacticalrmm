package servicemail

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxMediaBytes = 10 * 1024 * 1024

type Media struct {
	Name, MIME string
	Data       []byte
}

// References come only from authenticated provider webhooks, never from staff URLs.
type MediaRef struct {
	RemoteID string `json:"remote_id"`
	Name     string `json:"name"`
	MIME     string `json:"mime"`
}

var opaqueMediaID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,512}$`)
var twilioMediaPath = regexp.MustCompile(`^/2010-04-01/Accounts/(AC[0-9a-fA-F]{32})/Messages/((?:SM|MM)[0-9a-fA-F]{32})/Media/ME[0-9a-fA-F]{32}$`)

func SafeMediaName(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	if len(name) > 180 || name == "." || name == "/" || name == "" {
		return "attachment"
	}
	return name
}

// Sniff actual bytes and inspect Office containers; never serve HTML, SVG or executables.
func ValidateMedia(m Media) (Media, error) {
	m.Name = SafeMediaName(m.Name)
	if len(m.Data) == 0 || len(m.Data) > MaxMediaBytes {
		return Media{}, errors.New("file size must be between 1 byte and 10 MiB")
	}
	detected := strings.Split(http.DetectContentType(m.Data), ";")[0]
	ext := strings.ToLower(path.Ext(m.Name))
	ok := false
	switch ext {
	case ".jpg", ".jpeg":
		m.MIME = "image/jpeg"
		ok = detected == m.MIME
	case ".png":
		m.MIME = "image/png"
		ok = detected == m.MIME
	case ".pdf":
		m.MIME = "application/pdf"
		ok = detected == m.MIME
	case ".txt":
		m.MIME = "text/plain"
		ok = detected == m.MIME && utf8.Valid(m.Data) && !bytes.ContainsRune(m.Data, 0)
	case ".docx", ".xlsx", ".pptx":
		folder := map[string]string{".docx": "word/", ".xlsx": "xl/", ".pptx": "ppt/"}[ext]
		format := map[string]string{".docx": "wordprocessingml.document", ".xlsx": "spreadsheetml.sheet", ".pptx": "presentationml.presentation"}[ext]
		m.MIME = "application/vnd.openxmlformats-officedocument." + format
		z, e := zip.NewReader(bytes.NewReader(m.Data), int64(len(m.Data)))
		if e == nil && len(z.File) < 2000 {
			content, document, bad := false, false, false
			for _, f := range z.File {
				if f.Name == "[Content_Types].xml" {
					content = true
				}
				if strings.HasPrefix(f.Name, folder) {
					document = true
				}
				if strings.Contains(strings.ToLower(f.Name), "vbaproject") || strings.HasSuffix(strings.ToLower(f.Name), ".exe") {
					bad = true
				}
			}
			ok = content && document && !bad
		}
	}
	if !ok {
		return Media{}, errors.New("supported files: JPEG, PNG, PDF, TXT, DOCX, XLSX, PPTX; content must match extension")
	}
	return m, nil
}
func ValidateMediaFor(provider string, m Media, caption string) error {
	if strings.ContainsRune(caption, 0) || utf8.RuneCountInString(caption) > 1024 {
		return errors.New("media captions support at most 1024 characters")
	}
	if strings.HasPrefix(m.MIME, "image/") && len(m.Data) > 5*1024*1024 {
		return errors.New("images support at most 5 MiB")
	}
	if provider == "twilio" && (m.MIME == "text/plain" || (!strings.HasPrefix(m.MIME, "image/") && caption != "")) {
		return errors.New("Twilio documents need an empty caption; TXT is not supported")
	}
	return nil
}
func readMediaResponse(res *http.Response, name string) (Media, error) {
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > MaxMediaBytes {
		return Media{}, errors.New("media unavailable or too large")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxMediaBytes+1))
	if err != nil {
		return Media{}, errors.New("media download unavailable")
	}
	return ValidateMedia(Media{Name: name, Data: data})
}
func extensionFor(mime string) string {
	return map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "application/pdf": ".pdf", "text/plain": ".txt", "application/vnd.openxmlformats-officedocument.wordprocessingml.document": ".docx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": ".xlsx", "application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx"}[mime]
}
func MediaName(name, mime string) string {
	if name == "" {
		name = "attachment" + extensionFor(mime)
	}
	return SafeMediaName(name)
}

func mediaPart(w *multipart.Writer, field string, m Media) (io.Writer, error) {
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": field, "filename": m.Name}))
	h.Set("Content-Type", m.MIME)
	return w.CreatePart(h)
}

func (t *Telegram) DownloadMedia(ctx context.Context, ref MediaRef) (Media, error) {
	if !opaqueMediaID.MatchString(ref.RemoteID) {
		return Media{}, errors.New("invalid media ID")
	}
	var f struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	if t.call(ctx, "getFile", map[string]string{"file_id": ref.RemoteID}, &f) != nil || f.Size > MaxMediaBytes || f.Path == "" || strings.HasPrefix(f.Path, "/") || strings.Contains(f.Path, "..") || strings.ContainsAny(f.Path, "?\\#%") {
		return Media{}, errors.New("Telegram file unavailable")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.telegram.org/file/bot"+t.Token+"/"+f.Path, nil)
	res, err := providerHTTP(t.Client).Do(req)
	if err != nil {
		return Media{}, errors.New("Telegram download unavailable")
	}
	return readMediaResponse(res, MediaName(ref.Name, ref.MIME))
}
func (t *Telegram) SendMedia(ctx context.Context, to, caption string, m Media, _ string) (string, error) {
	if t.Validate() != nil || !TelegramChat.MatchString(to) || ValidateMediaFor("telegram", m, caption) != nil {
		return "", errors.New("invalid Telegram media reply")
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	w.WriteField("chat_id", to)
	w.WriteField("caption", caption)
	method, field := "sendDocument", "document"
	if strings.HasPrefix(m.MIME, "image/") {
		method, field = "sendPhoto", "photo"
	}
	f, err := mediaPart(w, field, m)
	if err != nil {
		return "", err
	}
	f.Write(m.Data)
	w.Close()
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+t.Token+"/"+method, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, err := providerHTTP(t.Client).Do(req)
	if err != nil {
		return "", errors.New("Telegram media result unavailable")
	}
	defer res.Body.Close()
	var result struct {
		OK     bool `json:"ok"`
		Result struct {
			ID int64 `json:"message_id"`
		} `json:"result"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&result) != nil || !result.OK || result.Result.ID < 1 {
		return "", errors.New("Telegram media not confirmed")
	}
	return fmt.Sprintf("telegram-out:%s:%s:%d", t.Account(), to, result.Result.ID), nil
}
func (t *TwilioWhatsApp) DownloadMedia(ctx context.Context, ref MediaRef) (Media, error) {
	u, err := url.Parse(ref.RemoteID)
	if err != nil || u.Scheme != "https" || u.Host != "api.twilio.com" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return Media{}, errors.New("invalid Twilio media")
	}
	match := twilioMediaPath.FindStringSubmatch(u.Path)
	if len(match) != 3 || match[1] != t.SID {
		return Media{}, errors.New("invalid Twilio media account")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	req.SetBasicAuth(t.SID, t.AuthToken)
	res, err := providerHTTP(t.Client).Do(req)
	if err != nil {
		return Media{}, errors.New("Twilio download unavailable")
	}
	// Twilio may return a signed CDN redirect. Credentials are never forwarded to it.
	if res.StatusCode == 302 || res.StatusCode == 307 {
		target, e := res.Location()
		res.Body.Close()
		if e != nil || target.Scheme != "https" || target.Port() != "" || target.User != nil || !(strings.HasSuffix(target.Hostname(), ".twiliocdn.com") || strings.HasSuffix(target.Hostname(), ".twilio.com")) {
			return Media{}, errors.New("untrusted Twilio media redirect")
		}
		req, _ = http.NewRequestWithContext(ctx, "GET", target.String(), nil)
		res, err = providerHTTP(t.Client).Do(req)
		if err != nil {
			return Media{}, errors.New("Twilio download unavailable")
		}
	}
	return readMediaResponse(res, MediaName(ref.Name, ref.MIME))
}
func (t *TwilioWhatsApp) SendMedia(ctx context.Context, to, caption string, m Media, mediaURL string) (string, error) {
	if t.Validate() != nil || !WhatsAppNumber.MatchString(to) || ValidateMediaFor("twilio", m, caption) != nil || !strings.HasPrefix(mediaURL, "https://") {
		return "", errors.New("invalid Twilio media reply")
	}
	return t.sendForm(ctx, url.Values{"From": {t.From}, "To": {to}, "Body": {caption}, "MediaUrl": {mediaURL}})
}
func (t *TwilioWhatsApp) sendForm(ctx context.Context, form url.Values) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://api.twilio.com/2010-04-01/Accounts/"+t.SID+"/Messages.json", strings.NewReader(form.Encode()))
	req.SetBasicAuth(t.SID, t.AuthToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := providerHTTP(t.Client).Do(req)
	if err != nil {
		return "", errors.New("Twilio message result unavailable")
	}
	defer res.Body.Close()
	var result struct {
		SID string `json:"sid"`
	}
	if res.StatusCode != 201 || json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&result) != nil || !TwilioMessageID.MatchString(result.SID) {
		return "", errors.New("Twilio message not confirmed")
	}
	return "twilio:" + result.SID, nil
}
func (w *WhatsApp) DownloadMedia(ctx context.Context, ref MediaRef) (Media, error) {
	if w.Validate() != nil || !WhatsAppID.MatchString(ref.RemoteID) {
		return Media{}, errors.New("invalid WhatsApp media")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://graph.facebook.com/"+w.Version+"/"+ref.RemoteID+"?phone_number_id="+w.PhoneID, nil)
	req.Header.Set("Authorization", "Bearer "+w.Token)
	res, err := providerHTTP(w.Client).Do(req)
	if err != nil {
		return Media{}, errors.New("WhatsApp media unavailable")
	}
	var info struct {
		URL  string `json:"url"`
		Size int64  `json:"file_size"`
	}
	e := json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&info)
	res.Body.Close()
	u, parseErr := url.Parse(info.URL)
	if e != nil || res.StatusCode != 200 || info.Size > MaxMediaBytes || parseErr != nil || u.Scheme != "https" || u.Port() != "" || u.User != nil || !(u.Hostname() == "lookaside.fbsbx.com" || strings.HasSuffix(u.Hostname(), ".fbcdn.net")) {
		return Media{}, errors.New("WhatsApp media location unavailable")
	}
	req, _ = http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	req.Header.Set("Authorization", "Bearer "+w.Token)
	res, err = providerHTTP(w.Client).Do(req)
	if err != nil {
		return Media{}, errors.New("WhatsApp download unavailable")
	}
	return readMediaResponse(res, MediaName(ref.Name, ref.MIME))
}
func (w *WhatsApp) SendMedia(ctx context.Context, to, caption string, m Media, _ string) (string, error) {
	if w.Validate() != nil || !WhatsAppID.MatchString(to) || ValidateMediaFor("meta", m, caption) != nil {
		return "", errors.New("invalid WhatsApp media reply")
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	form.WriteField("messaging_product", "whatsapp")
	form.WriteField("type", m.MIME)
	part, _ := mediaPart(form, "file", m)
	part.Write(m.Data)
	form.Close()
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://graph.facebook.com/"+w.Version+"/"+w.PhoneID+"/media", &body)
	req.Header.Set("Authorization", "Bearer "+w.Token)
	req.Header.Set("Content-Type", form.FormDataContentType())
	res, err := providerHTTP(w.Client).Do(req)
	if err != nil {
		return "", errors.New("WhatsApp upload unavailable")
	}
	var result struct {
		ID string `json:"id"`
	}
	e := json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&result)
	res.Body.Close()
	if e != nil || res.StatusCode != 200 || !WhatsAppID.MatchString(result.ID) {
		return "", errors.New("WhatsApp upload not confirmed")
	}
	typ := "document"
	if strings.HasPrefix(m.MIME, "image/") {
		typ = "image"
	}
	data := map[string]any{"id": result.ID}
	if caption != "" {
		data["caption"] = caption
	}
	if typ == "document" {
		data["filename"] = m.Name
	}
	return w.sendPayload(ctx, map[string]any{"messaging_product": "whatsapp", "to": to, "type": typ, typ: data})
}
func (w *WhatsApp) sendPayload(ctx context.Context, payload any) (string, error) {
	body, _ := json.Marshal(payload)
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://graph.facebook.com/"+w.Version+"/"+w.PhoneID+"/messages", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+w.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := providerHTTP(w.Client).Do(req)
	if err != nil {
		return "", errors.New("WhatsApp result unavailable")
	}
	defer res.Body.Close()
	var out struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&out) != nil || len(out.Messages) != 1 || out.Messages[0].ID == "" || len(out.Messages[0].ID) > 512 {
		return "", errors.New("WhatsApp message not confirmed")
	}
	return out.Messages[0].ID, nil
}
