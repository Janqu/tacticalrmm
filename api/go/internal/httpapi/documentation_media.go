package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Videos and animated SVGs belong to one documentation article (migration 108). Both are
// encrypted with the attachment keyring before they reach S3. Videos are uploaded in
// fixed-size parts (S3 multipart) so no request holds more than one part in memory, and
// they are played through HTTP Range requests that decrypt only the covering chunks.
const (
	articleMediaTable   = "go_service_article_media"
	docVideoPartSize    = 8 << 20 // whole 64 KiB chunks; S3 needs ≥ 5 MiB per part
	docVideoMinPartSize = 5 << 20 // MCP uploads: smallest S3 part, keeps one tool call small
	docVideoPerArticle  = 20
	docSVGPerArticle    = 50
	docMediaGrace       = 24 * time.Hour // detached media and stale uploads
	docStreamTTL        = 30 * time.Minute
	docStreamWindow     = 8 << 20 // largest answer to an open-ended Range request
)

// docVideoParts bounds concurrent part uploads (each holds one plain and one encrypted part).
var docVideoParts = make(chan struct{}, 4)

// docVideoMaxBytes is QDT_DOC_VIDEO_MAX_BYTES (default 500 MiB, 1 MiB to 10 GiB).
func docVideoMaxBytes() int64 {
	n, err := strconv.ParseInt(os.Getenv("QDT_DOC_VIDEO_MAX_BYTES"), 10, 64)
	if err != nil || n < 1<<20 || n > 10<<30 {
		return 500 << 20
	}
	return n
}

type articleMedia struct {
	ID            int64 `gorm:"primaryKey"`
	RecordID      int64
	Kind          string
	Name          string
	MIME          string `gorm:"column:mime"`
	Size          int64
	Storage       string
	ObjectKey     string
	KeyID         string
	EncKey        []byte
	EncHeader     []byte
	UploadID      *string
	PartSize      int64
	PartsDone     int
	Etags         json.RawMessage `gorm:"type:jsonb"`
	EditList      json.RawMessage `gorm:"type:jsonb"`
	ScanStatus    string
	ScanScope     string
	ScanSignature string
	ScanAttempts  int
	ScannedAt     *time.Time
	DetachedAt    *time.Time
	CreatedBy     string
	CreatedAt     time.Time
	CompletedAt   *time.Time
}

func (m articleMedia) partsTotal() int {
	if m.PartSize < 1 {
		return 0
	}
	return int((m.Size + m.PartSize - 1) / m.PartSize)
}

type articleMediaView struct {
	ID         int64           `json:"id"`
	Kind       string          `json:"kind"`
	Name       string          `json:"name"`
	MIME       string          `json:"mime"`
	Size       int64           `json:"size"`
	Status     string          `json:"status"`
	PartsDone  int             `json:"parts_done"`
	PartsTotal int             `json:"parts_total"`
	PartSize   int64           `json:"part_size"`
	ScanStatus string          `json:"scan_status"`
	ScanScope  string          `json:"scan_scope"`
	EditList   json.RawMessage `json:"edit_list"`
	StreamURL  *string         `json:"stream_url"`
	Detached   bool            `json:"detached"`
	CreatedAt  time.Time       `json:"created_at"`
}

func (s *Server) mediaView(m articleMedia, contact bool) articleMediaView {
	v := articleMediaView{ID: m.ID, Kind: m.Kind, Name: m.Name, MIME: m.MIME, Size: m.Size, Status: "ready", PartsDone: m.PartsDone, PartsTotal: m.partsTotal(), PartSize: m.PartSize,
		ScanStatus: m.ScanStatus, ScanScope: m.ScanScope, EditList: m.EditList, Detached: m.DetachedAt != nil, CreatedAt: m.CreatedAt}
	if m.Storage == "uploading" {
		v.Status = "uploading"
	}
	if len(v.EditList) == 0 {
		v.EditList = json.RawMessage("null")
	}
	if m.Kind == "video" && v.Status == "ready" && mediaServable(m, contact) == nil && s.Attachments != nil {
		url := "/service_desk/media/videos/" + strconv.FormatInt(m.ID, 10) + "/stream/?t=" + s.streamToken(m.ID, contact, time.Now().Add(docStreamTTL))
		v.StreamURL = &url
	}
	return v
}

// mediaServable mirrors attachmentServable: contacts (portal, Hilfe app) only get files
// with a clean verdict; technicians get everything except infected files. A video plays
// in the browser's media decoder and an SVG renders script-free, so technicians may view
// pending or unchecked media (the UI shows the verdict).
func mediaServable(m articleMedia, contact bool) error {
	switch {
	case m.Storage != "s3":
		return fiber.NewError(409, "Der Upload ist noch nicht abgeschlossen.")
	case m.ScanStatus == avscan.Infected:
		return fiber.NewError(403, "Virus gefunden: "+m.ScanSignature+". Die Datei wird nicht ausgeliefert.")
	case contact && m.ScanStatus != avscan.Clean:
		return fiber.NewError(409, "Die Datei wurde noch nicht auf Viren geprüft.")
	}
	return nil
}

// Stream tokens let a <video> element (which cannot send the Authorization header) load
// one video for docStreamTTL. They are issued only after the article check and name the
// audience, so a contact token never plays an unchecked video.
func (s *Server) streamToken(id int64, contact bool, until time.Time) string {
	audience := "s"
	if contact {
		audience = "p"
	}
	payload := fmt.Sprintf("v1.%d.%d.%s", id, until.Unix(), audience)
	mac := s.Attachments.Keys.MAC("doc-video-stream", []byte(payload))[:16]
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(mac)
}

func (s *Server) checkStreamToken(token string, id int64, now time.Time) (contact bool, ok bool) {
	if s.Attachments == nil || len(token) > 200 {
		return false, false
	}
	encoded, sig, found := strings.Cut(token, ".")
	payload, err1 := base64.RawURLEncoding.DecodeString(encoded)
	mac, err2 := base64.RawURLEncoding.DecodeString(sig)
	if !found || err1 != nil || err2 != nil || !hmac.Equal(mac, s.Attachments.Keys.MAC("doc-video-stream", payload)[:16]) {
		return false, false
	}
	parts := strings.Split(string(payload), ".")
	if len(parts) != 4 || parts[0] != "v1" || parts[1] != strconv.FormatInt(id, 10) || (parts[3] != "s" && parts[3] != "p") {
		return false, false
	}
	until, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || now.Unix() > until {
		return false, false
	}
	return parts[3] == "p", true
}

func (s *Server) registerDocumentationMedia(app *fiber.App) {
	base := "/service_desk/:kind/:pk<regex(^[0-9]+$)>/"
	video := base + "videos/:media<regex(^[0-9]+$)>/"
	app.Get(base+"media/", s.authenticate, serviceRecordReadPermission, s.articleMediaList)
	// Per user, across browser and MCP: new videos and SVG uploads or replacements.
	uploads := limiter.New(limiter.Config{Max: 60, Expiration: 10 * time.Minute, KeyGenerator: func(c fiber.Ctx) string { return strconv.FormatInt(principal(c).User.ID, 10) }})
	app.Post(base+"videos/", s.authenticate, serviceRecordWritePermission, uploads, s.articleVideoCreate)
	app.Put(video+"parts/:part<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, s.articleVideoPart)
	app.Post(video+"complete/", s.authenticate, serviceRecordWritePermission, s.articleVideoComplete)
	app.Put(video+"edit/", s.authenticate, serviceRecordWritePermission, s.articleVideoEdit)
	app.Delete(video, s.authenticate, serviceRecordWritePermission, s.articleMediaDelete)
	app.Post(base+"svgs/", s.authenticate, serviceRecordWritePermission, uploads, s.articleSVGUpload)
	app.Put(base+"svgs/:media<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, uploads, s.articleSVGReplace)
	app.Delete(base+"svgs/:media<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, s.articleMediaDelete)
	app.Get(base+"svgs/:media<regex(^[0-9]+$)>/", s.authenticate, serviceRecordReadPermission, s.articleSVGServe)
	portal := "/service_desk/portal/articles/:pk<regex(^[0-9]+$)>/"
	app.Get(portal+"media/", s.portalAuthenticate, s.articleMediaList)
	app.Get(portal+"svgs/:media<regex(^[0-9]+$)>/", s.portalAuthenticate, s.articleSVGServe)
	rate := limiter.New(limiter.Config{Max: 900, Expiration: time.Minute, KeyGenerator: loginIP})
	app.Get("/service_desk/media/videos/:media<regex(^[0-9]+$)>/stream/", rate, s.articleVideoStream)
}

// mediaArticle returns the article the caller may read: technicians within their site
// scope, contacts (portal session or Hilfe-app device session) through the single
// portal visibility predicate.
func (s *Server) mediaArticle(c fiber.Ctx, lock bool) (int64, bool, error) {
	db := s.DB.WithContext(c.Context())
	if c.Locals("service_contact") != nil {
		id, err := identifier(c)
		if err != nil {
			return 0, true, err
		}
		var found int64
		if err := portalArticleVisible(db, portalContact(c)).Where("r.id=?", id).Select("r.id").Take(&found).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return 0, true, fiber.ErrNotFound
			}
			return 0, true, err
		}
		return found, true, nil
	}
	if c.Params("kind") != "articles" {
		return 0, false, fiber.ErrNotFound
	}
	r, err := serviceLoad(db, c, lock)
	return r.ID, false, err
}

func mediaID(c fiber.Ctx) (int64, error) {
	id, err := strconv.ParseInt(c.Params("media"), 10, 64)
	if err != nil || id < 1 {
		return 0, fiber.ErrNotFound
	}
	return id, nil
}

func (s *Server) loadMedia(c fiber.Ctx, recordID int64, kind string) (articleMedia, error) {
	var m articleMedia
	id, err := mediaID(c)
	if err != nil {
		return m, err
	}
	err = s.DB.WithContext(c.Context()).Table(articleMediaTable).Where("id=? AND record_id=? AND kind=?", id, recordID, kind).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return m, fiber.ErrNotFound
	}
	return m, err
}

func (s *Server) requireMediaStore() error {
	if s.Attachments == nil {
		return fiber.NewError(503, "Der verschlüsselte Medienspeicher (S3) ist nicht eingerichtet.")
	}
	return nil
}

func (s *Server) articleMediaList(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	recordID, contact, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	q := s.DB.WithContext(c.Context()).Table(articleMediaTable).Where("record_id=?", recordID)
	if contact {
		q = q.Where("storage='s3' AND scan_status='clean' AND detached_at IS NULL")
	}
	var rows []articleMedia
	if err := q.Omit("enc_key", "etags").Order("id").Limit(docVideoPerArticle + docSVGPerArticle + 10).Find(&rows).Error; err != nil {
		return err
	}
	videos, svgs := []articleMediaView{}, []articleMediaView{}
	for _, m := range rows {
		if m.Kind == "video" {
			videos = append(videos, s.mediaView(m, contact))
		} else {
			svgs = append(svgs, s.mediaView(m, contact))
		}
	}
	out := fiber.Map{"videos": videos, "svgs": svgs}
	if !contact {
		out["max_video_bytes"], out["part_size"], out["storage"] = docVideoMaxBytes(), docVideoPartSize, s.Attachments != nil
	}
	return c.JSON(out)
}

func cleanMediaName(raw string) (string, error) {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return "", fiber.NewError(400, "Bitte einen Dateinamen mit höchstens 120 Zeichen verwenden.")
	}
	return name, nil
}

// newMediaRow reserves an id first, because the encryption context names the row.
func newMediaRow(tx *gorm.DB) (int64, error) {
	var id int64
	err := tx.Raw("SELECT nextval(pg_get_serial_sequence('" + articleMediaTable + "','id'))").Scan(&id).Error
	return id, err
}

func (s *Server) articleVideoCreate(c fiber.Ctx) error {
	if err := s.requireMediaStore(); err != nil {
		return err
	}
	recordID, _, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	var input struct {
		Name     string `json:"name"`
		Size     int64  `json:"size"`
		PartSize int64  `json:"part_size"` // optional: smaller parts for MCP clients
	}
	if json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	if input.PartSize == 0 {
		input.PartSize = docVideoPartSize
	}
	// Whole encryption chunks, and S3 needs at least 5 MiB for every part but the last.
	if input.PartSize < docVideoMinPartSize || input.PartSize > docVideoPartSize || input.PartSize%attachcrypt.ChunkSize != 0 {
		return fiber.NewError(400, "Ungültige Teilgröße.")
	}
	name, err := cleanMediaName(input.Name)
	if err != nil {
		return err
	}
	if input.Size < 1 || input.Size > docVideoMaxBytes() {
		return fiber.NewError(413, fmt.Sprintf("Videos dürfen höchstens %d MiB groß sein.", docVideoMaxBytes()>>20))
	}
	db := s.DB.WithContext(c.Context())
	var counts struct{ Total, Uploading int64 }
	if err := db.Table(articleMediaTable).Where("record_id=? AND kind='video'", recordID).Select("count(*) AS total, count(*) FILTER (WHERE storage='uploading') AS uploading").Scan(&counts).Error; err != nil {
		return err
	}
	if counts.Total >= docVideoPerArticle || counts.Uploading >= 3 {
		return fiber.NewError(409, "Zu viele Videos oder offene Uploads in diesem Artikel.")
	}
	id, err := newMediaRow(db)
	if err != nil {
		return err
	}
	key, err := s.Attachments.newMediaKey()
	if err != nil {
		return err
	}
	_, keyID, wrapped, header, err := s.Attachments.Keys.NewStream(mediaContext(key, id), input.Size)
	if err != nil {
		return err
	}
	uploadID, err := s.Attachments.CreateMultipart(c.Context(), key)
	if err != nil {
		return fiber.NewError(502, "Der Medienspeicher ist nicht erreichbar.")
	}
	now := time.Now().UTC()
	m := articleMedia{ID: id, RecordID: recordID, Kind: "video", Name: name, Size: input.Size, Storage: "uploading", ObjectKey: key, KeyID: keyID, EncKey: wrapped, EncHeader: header,
		UploadID: &uploadID, PartSize: input.PartSize, Etags: json.RawMessage("[]"), ScanStatus: avscan.Pending, CreatedBy: principal(c).User.Username, CreatedAt: now, DetachedAt: &now}
	// New media count as detached until an article save references them.
	if err := db.Table(articleMediaTable).Omit("edit_list").Create(&m).Error; err != nil {
		_ = s.Attachments.AbortMultipart(context.WithoutCancel(c.Context()), key, uploadID)
		return err
	}
	c.Status(201)
	return c.JSON(s.mediaView(m, false))
}

// sniffVideo checks the container signature, never the file name: ISO BMFF (mp4, mov)
// starts with a box whose type is ftyp (or a QuickTime atom), WebM with the EBML magic
// and the "webm" doctype.
func sniffVideo(head []byte) (string, bool) {
	if len(head) >= 12 {
		switch string(head[4:8]) {
		case "ftyp":
			if string(head[8:12]) == "qt  " {
				return "video/quicktime", true
			}
			return "video/mp4", true
		case "moov", "mdat", "wide", "free", "skip":
			return "video/quicktime", true
		}
	}
	if len(head) >= 4 && bytes.Equal(head[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		window := head[:min(len(head), 64)]
		if bytes.Contains(window, []byte{0x42, 0x82, 0x84, 'w', 'e', 'b', 'm'}) || bytes.Contains(window, []byte("webm")) {
			return "video/webm", true
		}
	}
	return "", false
}

func (s *Server) articleVideoPart(c fiber.Ctx) error {
	if err := s.requireMediaStore(); err != nil {
		return err
	}
	recordID, _, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	m, err := s.loadMedia(c, recordID, "video")
	if err != nil {
		return err
	}
	part, err := strconv.Atoi(c.Params("part"))
	if err != nil || m.Storage != "uploading" || m.UploadID == nil {
		return fiber.NewError(409, "Für dieses Video läuft kein Upload.")
	}
	if part < 1 || part > m.partsTotal() || (part != m.PartsDone+1 && part != m.PartsDone) {
		return fiber.NewError(409, fmt.Sprintf("Als Nächstes wird Teil %d erwartet.", m.PartsDone+1))
	}
	offset := int64(part-1) * m.PartSize
	plain := c.Body()
	if int64(len(plain)) != min(m.PartSize, m.Size-offset) {
		return fiber.NewError(400, "Die Teilgröße passt nicht zur angekündigten Dateigröße.")
	}
	updates := map[string]any{"parts_done": part}
	if part == 1 {
		mime, ok := sniffVideo(plain[:min(len(plain), 64)])
		if !ok {
			return fiber.NewError(415, "Nur MP4-, WebM- und MOV-Videos werden angenommen.")
		}
		updates["mime"] = mime
	}
	st, err := s.Attachments.Keys.ResumeStream(m.KeyID, m.EncKey, m.EncHeader, mediaContext(m.ObjectKey, m.ID), m.Size)
	if err != nil {
		return err
	}
	select {
	case docVideoParts <- struct{}{}:
		defer func() { <-docVideoParts }()
	case <-c.Context().Done():
		return fiber.NewError(503, "Der Server ist ausgelastet. Bitte erneut versuchen.")
	}
	cipher := make([]byte, 0, len(plain)+len(plain)/attachcrypt.ChunkSize*16+64)
	if part == 1 {
		cipher = append(cipher, st.Header()...)
	}
	if cipher, err = st.SealChunks(cipher, offset/attachcrypt.ChunkSize, plain); err != nil {
		return err
	}
	etag, err := s.Attachments.UploadPart(c.Context(), m.ObjectKey, *m.UploadID, part, cipher)
	if err != nil {
		return fiber.NewError(502, "Der Teil konnte nicht im Medienspeicher abgelegt werden. Bitte erneut senden.")
	}
	var etags []string
	_ = json.Unmarshal(m.Etags, &etags)
	etags = append(etags[:min(len(etags), part-1)], etag)
	encoded, _ := json.Marshal(etags)
	updates["etags"] = string(encoded)
	result := s.DB.WithContext(c.Context()).Table(articleMediaTable).Where("id=? AND storage='uploading' AND parts_done IN (?,?)", m.ID, part-1, part).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fiber.NewError(409, "Der Upload wurde inzwischen geändert. Bitte Status neu laden.")
	}
	return c.JSON(fiber.Map{"parts_done": part})
}

func (s *Server) articleVideoComplete(c fiber.Ctx) error {
	if err := s.requireMediaStore(); err != nil {
		return err
	}
	recordID, _, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	m, err := s.loadMedia(c, recordID, "video")
	if err != nil {
		return err
	}
	if m.Storage == "s3" {
		return c.JSON(s.mediaView(m, false)) // repeated completion
	}
	var etags []string
	_ = json.Unmarshal(m.Etags, &etags)
	if m.UploadID == nil || m.PartsDone != m.partsTotal() || len(etags) != m.partsTotal() || m.MIME == "" {
		return fiber.NewError(409, "Es fehlen noch Teile des Videos.")
	}
	if err := s.Attachments.CompleteMultipart(c.Context(), m.ObjectKey, *m.UploadID, etags); err != nil {
		return fiber.NewError(502, "Das Video konnte im Medienspeicher nicht zusammengesetzt werden.")
	}
	now := time.Now().UTC()
	result := s.DB.WithContext(c.Context()).Table(articleMediaTable).Where("id=? AND storage='uploading'", m.ID).
		Updates(map[string]any{"storage": "s3", "upload_id": nil, "etags": "[]", "completed_at": now, "scan_status": avscan.Pending})
	if result.Error != nil {
		return result.Error
	}
	m.Storage, m.UploadID, m.CompletedAt, m.ScanStatus = "s3", nil, &now, avscan.Pending
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "add", Message: "Article video uploaded",
		AfterValue: map[string]any{"id": recordID, "kind": "articles", "media_id": m.ID, "size": m.Size, "mime": m.MIME}}); err != nil {
		return err
	}
	return c.JSON(s.mediaView(m, false))
}

// editList is the non-destructive cut: kept segments, chapters and a poster frame, all
// in seconds of the original video. The player skips everything outside the segments.
type editList struct {
	Version  int     `json:"version"`
	Duration float64 `json:"duration"`
	Segments []struct {
		Start float64 `json:"start"`
		End   float64 `json:"end"`
	} `json:"segments"`
	Chapters []struct {
		Time  float64 `json:"time"`
		Title string  `json:"title"`
	} `json:"chapters"`
	Poster *float64 `json:"poster"`
}

func validEditList(raw []byte) (json.RawMessage, error) {
	invalid := func(why string) error { return fiber.NewError(400, "Ungültige Schnittliste: "+why) }
	if len(raw) > 32<<10 {
		return nil, invalid("höchstens 32 KiB.")
	}
	var list editList
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&list) != nil || list.Version != 1 {
		return nil, invalid("erwartet {version:1, duration, segments, chapters, poster}.")
	}
	if !finite(list.Duration) || list.Duration <= 0 || list.Duration > 24*3600 {
		return nil, invalid("die Videolänge muss zwischen 0 und 24 Stunden liegen.")
	}
	if len(list.Segments) == 0 || len(list.Segments) > 200 || len(list.Chapters) > 100 {
		return nil, invalid("1 bis 200 Abschnitte und höchstens 100 Kapitel.")
	}
	previous := -1.0
	for _, seg := range list.Segments {
		if !finite(seg.Start) || !finite(seg.End) || seg.Start < 0 || seg.End > list.Duration+0.5 || seg.End-seg.Start < 0.05 || seg.Start < previous {
			return nil, invalid("Abschnitte müssen aufsteigend sortiert sein, dürfen sich nicht überlappen, sind mindestens 0,05 s lang und liegen innerhalb der Videolänge.")
		}
		previous = seg.End
	}
	kept := func(t float64) bool {
		for _, seg := range list.Segments {
			if t >= seg.Start && t <= seg.End {
				return true
			}
		}
		return false
	}
	for i := range list.Chapters {
		ch := &list.Chapters[i]
		ch.Title = strings.TrimSpace(ch.Title)
		if !finite(ch.Time) || !kept(ch.Time) {
			return nil, invalid("jedes Kapitel muss in einem behaltenen Abschnitt beginnen.")
		}
		if ch.Title == "" || utf8.RuneCountInString(ch.Title) > 120 || strings.IndexFunc(ch.Title, unicode.IsControl) >= 0 {
			return nil, invalid("Kapiteltitel brauchen 1 bis 120 Zeichen ohne Steuerzeichen.")
		}
	}
	if list.Poster != nil && (!finite(*list.Poster) || *list.Poster < 0 || *list.Poster > list.Duration+0.5) {
		return nil, invalid("das Vorschaubild muss innerhalb der Videolänge liegen.")
	}
	clean, err := json.Marshal(list)
	return clean, err
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func (s *Server) articleVideoEdit(c fiber.Ctx) error {
	recordID, _, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	m, err := s.loadMedia(c, recordID, "video")
	if err != nil {
		return err
	}
	var clean json.RawMessage
	if !bytes.Equal(bytes.TrimSpace(c.Body()), []byte("null")) {
		if clean, err = validEditList(c.Body()); err != nil {
			return err
		}
	}
	var value any
	if clean != nil {
		value = string(clean)
	}
	if err := s.DB.WithContext(c.Context()).Table(articleMediaTable).Where("id=?", m.ID).Update("edit_list", value).Error; err != nil {
		return err
	}
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Article video edit list saved",
		AfterValue: map[string]any{"id": recordID, "kind": "articles", "media_id": m.ID, "edit_list": value}}); err != nil {
		return err
	}
	m.EditList = clean
	return c.JSON(s.mediaView(m, false))
}

func (s *Server) articleMediaDelete(c fiber.Ctx) error {
	recordID, _, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	kind := "video"
	if strings.Contains(c.Path(), "/svgs/") {
		kind = "svg"
	}
	m, err := s.loadMedia(c, recordID, kind)
	if err != nil {
		return err
	}
	if err := s.DB.WithContext(c.Context()).Table(articleMediaTable).Where("id=?", m.ID).Delete(&articleMedia{}).Error; err != nil {
		return err
	}
	// Best effort; the janitor removes anything left behind.
	if s.Attachments != nil {
		ctx := context.WithoutCancel(c.Context())
		if m.UploadID != nil {
			_ = s.Attachments.AbortMultipart(ctx, m.ObjectKey, *m.UploadID)
		} else {
			_ = s.Attachments.Delete(ctx, m.ObjectKey)
		}
	}
	_ = audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "delete", Message: "Article media deleted",
		AfterValue: map[string]any{"id": recordID, "kind": "articles", "media_id": m.ID, "media_kind": m.Kind}})
	return c.SendStatus(204)
}

// svgUploadView reports what the sanitizer removed, so the author can fix the source.
type svgUploadView struct {
	articleMediaView
	Removed []string `json:"removed"`
}

// sealSVG sanitizes, scans, encrypts and stores an SVG under a new object key for media
// id. The returned row carries the storage and scan fields only.
func (s *Server) sealSVG(c fiber.Ctx, id int64, body []byte) (articleMedia, []string, error) {
	var m articleMedia
	if len(body) > svgMaxBytes {
		return m, nil, fiber.NewError(413, "SVG-Animationen dürfen höchstens 2 MiB groß sein.")
	}
	clean, removed, err := sanitizeSVGReport(body)
	if err != nil {
		return m, nil, fiber.NewError(422, "Die SVG-Datei ist ungültig oder enthält nicht erlaubte Inhalte (DOCTYPE, Entitäten, Verarbeitungsanweisungen, unsicheres CSS in <style> oder fehlerhaftes XML).")
	}
	verdict := s.Scanner.Scan(c.Context(), clean)
	if verdict.Status == avscan.Infected {
		return m, nil, fiber.NewError(422, "Virus gefunden: "+verdict.Signature)
	}
	key, err := s.Attachments.newMediaKey()
	if err != nil {
		return m, nil, err
	}
	st, keyID, wrapped, header, err := s.Attachments.Keys.NewStream(mediaContext(key, id), int64(len(clean)))
	if err != nil {
		return m, nil, err
	}
	object, err := st.SealChunks(header, 0, clean)
	if err != nil {
		return m, nil, err
	}
	res, err := s.Attachments.do(c.Context(), "PUT", key, nil, object)
	if err != nil {
		return m, nil, fiber.NewError(502, "Der Medienspeicher ist nicht erreichbar.")
	}
	res.Body.Close()
	now := time.Now().UTC()
	m = articleMedia{ID: id, Size: int64(len(clean)), ObjectKey: key, KeyID: keyID, EncKey: wrapped, EncHeader: header,
		ScanStatus: verdict.Status, ScanSignature: verdict.Signature, CompletedAt: &now}
	if verdict.Status == avscan.Clean {
		m.ScanScope = "full"
	}
	if verdict.Status != avscan.Pending {
		m.ScannedAt = &now
	}
	return m, removed, nil
}

func (s *Server) articleSVGUpload(c fiber.Ctx) error {
	if err := s.requireMediaStore(); err != nil {
		return err
	}
	recordID, _, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	// Browsers only send Latin-1 header values, so the client percent-encodes the name.
	name, decodeErr := url.PathUnescape(c.Get("X-File-Name", "animation.svg"))
	if decodeErr != nil {
		name = "animation.svg"
	}
	if name, err = cleanMediaName(name); err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var count int64
	if err := db.Table(articleMediaTable).Where("record_id=? AND kind='svg'", recordID).Count(&count).Error; err != nil {
		return err
	}
	if count >= docSVGPerArticle {
		return fiber.NewError(409, "Zu viele Animationen in diesem Artikel.")
	}
	id, err := newMediaRow(db)
	if err != nil {
		return err
	}
	m, removed, err := s.sealSVG(c, id, c.Body())
	if err != nil {
		return err
	}
	m.RecordID, m.Kind, m.Name, m.MIME, m.Storage, m.Etags = recordID, "svg", name, "image/svg+xml", "s3", json.RawMessage("[]")
	m.CreatedBy, m.CreatedAt, m.DetachedAt = principal(c).User.Username, *m.CompletedAt, m.CompletedAt
	if err := db.Table(articleMediaTable).Omit("edit_list").Create(&m).Error; err != nil {
		_ = s.Attachments.Delete(context.WithoutCancel(c.Context()), m.ObjectKey)
		return err
	}
	if err := audit.Write(db, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "add", Message: "Article SVG uploaded",
		AfterValue: map[string]any{"id": recordID, "kind": "articles", "media_id": m.ID, "size": m.Size, "removed": removed}}); err != nil {
		return err
	}
	c.Status(201)
	return c.JSON(svgUploadView{s.mediaView(m, false), removed})
}

// articleSVGReplace stores a new version of an SVG under the same id, so the article
// body keeps referring to it. The old object is deleted (or left to the janitor).
func (s *Server) articleSVGReplace(c fiber.Ctx) error {
	if err := s.requireMediaStore(); err != nil {
		return err
	}
	recordID, _, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	old, err := s.loadMedia(c, recordID, "svg")
	if err != nil {
		return err
	}
	m, removed, err := s.sealSVG(c, old.ID, c.Body())
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	result := db.Table(articleMediaTable).Where("id=? AND object_key=?", old.ID, old.ObjectKey).Updates(map[string]any{
		"object_key": m.ObjectKey, "key_id": m.KeyID, "enc_key": m.EncKey, "enc_header": m.EncHeader, "size": m.Size, "completed_at": m.CompletedAt,
		"scan_status": m.ScanStatus, "scan_scope": m.ScanScope, "scan_signature": m.ScanSignature, "scanned_at": m.ScannedAt, "scan_attempts": 0})
	if result.Error != nil || result.RowsAffected != 1 {
		_ = s.Attachments.Delete(context.WithoutCancel(c.Context()), m.ObjectKey)
		if result.Error != nil {
			return result.Error
		}
		return fiber.NewError(409, "Die Animation wurde inzwischen geändert. Bitte neu laden.")
	}
	_ = s.Attachments.Delete(context.WithoutCancel(c.Context()), old.ObjectKey) // best effort; the janitor removes orphans
	if err := audit.Write(db, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Article SVG replaced",
		BeforeValue: map[string]any{"size": old.Size}, AfterValue: map[string]any{"id": recordID, "kind": "articles", "media_id": old.ID, "size": m.Size, "removed": removed}}); err != nil {
		return err
	}
	old.ObjectKey, old.KeyID, old.EncKey, old.EncHeader, old.Size, old.CompletedAt = m.ObjectKey, m.KeyID, m.EncKey, m.EncHeader, m.Size, m.CompletedAt
	old.ScanStatus, old.ScanScope, old.ScanSignature, old.ScannedAt = m.ScanStatus, m.ScanScope, m.ScanSignature, m.ScannedAt
	return c.JSON(svgUploadView{s.mediaView(old, false), removed})
}

// articleSVGServe sends the sanitized SVG with headers that keep it inert even when it
// is opened directly: no script, no external loads, never sniffed as HTML.
func (s *Server) articleSVGServe(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	recordID, contact, err := s.mediaArticle(c, false)
	if err != nil {
		return err
	}
	m, err := s.loadMedia(c, recordID, "svg")
	if err != nil {
		return err
	}
	if err := mediaServable(m, contact); err != nil {
		return err
	}
	if contact && m.DetachedAt != nil {
		return fiber.ErrNotFound
	}
	if err := s.requireMediaStore(); err != nil {
		return err
	}
	data, err := s.Attachments.readMedia(c.Context(), m, 0, m.Size-1)
	if err != nil {
		return fiber.NewError(502, "Die Animation konnte nicht geladen werden.")
	}
	c.Set("Content-Type", "image/svg+xml")
	c.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Disposition", "inline")
	c.Set("Referrer-Policy", "no-referrer")
	return c.Send(data)
}

// parseRange reads one "bytes=" range; open-ended ranges are capped at docStreamWindow.
func parseRange(header string, size int64) (start, end int64, ok bool) {
	spec, found := strings.CutPrefix(strings.TrimSpace(header), "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	a, b, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false
	}
	var err error
	switch {
	case a == "": // suffix: last b bytes
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n < 1 {
			return 0, 0, false
		}
		start, end = max(0, size-n), size-1
	default:
		if start, err = strconv.ParseInt(a, 10, 64); err != nil || start < 0 || start >= size {
			return 0, 0, false
		}
		if b == "" {
			end = min(size-1, start+docStreamWindow-1)
		} else if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
			return 0, 0, false
		}
		end = min(end, size-1)
	}
	return start, end, true
}

// mediaReader streams plaintext window by window; each window is fetched, verified and
// decrypted before any of its bytes are written, so a tampered object ends the response
// instead of delivering altered bytes.
type mediaReader struct {
	store    *AttachmentStore
	media    articleMedia
	pos, end int64 // next byte, last byte (inclusive)
	buf      []byte
}

func (r *mediaReader) Read(p []byte) (int, error) {
	if len(r.buf) == 0 {
		if r.pos > r.end {
			return 0, io.EOF
		}
		last := min(r.end, r.pos+2<<20-1)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		data, err := r.store.readMedia(ctx, r.media, r.pos, last)
		cancel()
		if err != nil {
			return 0, err
		}
		r.buf, r.pos = data, last+1
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (s *Server) articleVideoStream(c fiber.Ctx) error {
	id, err := mediaID(c)
	if err != nil {
		return err
	}
	contact, ok := s.checkStreamToken(c.Query("t"), id, time.Now())
	if !ok {
		return fiber.NewError(403, "Der Videolink ist abgelaufen. Bitte die Seite neu laden.")
	}
	var m articleMedia
	if err := s.DB.WithContext(c.Context()).Table(articleMediaTable).Where("id=? AND kind='video'", id).Take(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.ErrNotFound
		}
		return err
	}
	if err := mediaServable(m, contact); err != nil {
		return err
	}
	c.Set("Accept-Ranges", "bytes")
	c.Set("Content-Type", m.MIME)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Disposition", "inline")
	c.Set("Cache-Control", "private, max-age=600")
	c.Set("Referrer-Policy", "no-referrer")
	start, end := int64(0), m.Size-1
	if header := c.Get("Range"); header != "" {
		var ok bool
		if start, end, ok = parseRange(header, m.Size); !ok {
			c.Set("Content-Range", fmt.Sprintf("bytes */%d", m.Size))
			return c.SendStatus(416)
		}
		c.Status(206)
		c.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, m.Size))
	}
	// The first window is read before the status line goes out, so a broken object
	// or an unreachable store yields a proper error instead of a cut-off response.
	reader := &mediaReader{store: s.Attachments, media: m, pos: start, end: end}
	if _, err := reader.Read(nil); err != nil {
		if s.Logger != nil {
			s.Logger.Error("article video could not be read", "media_id", m.ID, "reason", err.Error())
		}
		c.Status(502)
		return fiber.NewError(502, "Das Video konnte nicht geladen werden.")
	}
	if c.Method() == fiber.MethodHead {
		c.Response().Header.SetContentLength(int(end - start + 1))
		return nil
	}
	return c.SendStream(reader, int(end-start+1))
}

// docMediaRefs collects the media ids an article body embeds (articleVideo, articleSvg).
func docMediaRefs(root *articleNode) []int64 {
	var out []int64
	var walk func(*articleNode)
	walk = func(n *articleNode) {
		for _, key := range []string{"videoId", "svgId"} {
			if v, ok := n.Attrs[key].(float64); ok && v >= 1 {
				out = append(out, int64(v))
			}
		}
		for i := range n.Content {
			walk(&n.Content[i])
		}
	}
	walk(root)
	return out
}

// markArticleMedia clears detached_at for embedded media and stamps it on the rest; the
// janitor deletes media that stayed detached for docMediaGrace.
func markArticleMedia(tx *gorm.DB, r serviceRecord) error {
	if r.Kind != "articles" || r.ID == 0 {
		return nil
	}
	refs := r.mediaRefs
	if refs == nil {
		refs = []int64{}
	}
	encoded, _ := json.Marshal(refs)
	return tx.Exec(`UPDATE `+articleMediaTable+` SET detached_at = CASE WHEN id IN (SELECT jsonb_array_elements_text(?::jsonb)::bigint) THEN NULL ELSE coalesce(detached_at, now()) END
		WHERE record_id=?`, string(encoded), r.ID).Error
}

// scanArticleMedia scans one finished upload. Files up to the clamd limit are scanned
// whole (scope full). Larger videos cannot pass clamd's StreamMaxLength, so the first and
// the last QDT_CLAMD_MAX_BYTES are scanned as two streams (scope head_tail); the verdict
// never claims a full scan. Container headers and trailing data are where droppers hide.
func (s *Server) scanArticleMedia(ctx context.Context, id int64) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var m articleMedia
		err := tx.Table(articleMediaTable).Where("id=? AND storage='s3' AND scan_status IN ('pending','unscanned')", id).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Take(&m).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		result, scope := avscan.Result{Status: avscan.Unscanned, Signature: "Virenscanner nicht eingerichtet"}, ""
		if s.Scanner.Configured() {
			limit := s.Scanner.Limit()
			windows := [][2]int64{{0, min(m.Size, limit) - 1}}
			scope = "full"
			if m.Size > limit {
				windows = append(windows, [2]int64{max(limit, m.Size-limit), m.Size - 1})
				scope = "head_tail"
			}
			result = avscan.Result{Status: avscan.Clean}
			for _, w := range windows {
				data, err := s.Attachments.readMedia(ctx, m, w[0], w[1])
				if err != nil {
					return err
				}
				verdict := s.Scanner.Scan(ctx, data)
				if verdict.Status != avscan.Clean && result.Status != avscan.Infected {
					result = verdict
				}
			}
			if result.Status != avscan.Clean {
				scope = ""
			}
		}
		updates := map[string]any{"scan_status": result.Status, "scan_signature": result.Signature, "scan_scope": scope, "scanned_at": time.Now().UTC()}
		if result.Status == avscan.Unscanned && s.Scanner.Configured() {
			updates["scan_attempts"] = m.ScanAttempts + 1
		}
		if err := tx.Table(articleMediaTable).Where("id=?", id).Updates(updates).Error; err != nil {
			return err
		}
		if result.Status != avscan.Infected {
			return nil
		}
		return audit.Write(tx, audit.Entry{Username: "virenscanner", ObjectType: "service_desk", Action: "virus_found", Message: "Infected article media blocked",
			AfterValue: map[string]any{"id": m.RecordID, "kind": "articles", "media_id": m.ID, "name": m.Name, "signature": result.Signature}})
	})
}

// runArticleMediaWork is called from RunAttachmentScanner: it scans queued media and,
// every 15 minutes, runs the janitor.
func (s *Server) runArticleMediaWork(ctx context.Context, sweep bool) {
	if s.Attachments == nil {
		return
	}
	if sweep {
		if err := s.sweepArticleMedia(ctx, time.Now()); err != nil && ctx.Err() == nil && s.Logger != nil {
			s.Logger.Warn("documentation media janitor failed", "reason", err.Error())
		}
	}
	var ids []int64
	err := s.DB.WithContext(ctx).Table(articleMediaTable).Where(`storage='s3' AND (scan_status='pending' OR (? AND scan_status='unscanned' AND scan_attempts<6
		AND (scanned_at IS NULL OR scanned_at < now() - make_interval(mins => power(2, scan_attempts)::int))))`, s.Scanner.Configured()).Order("id").Limit(5).Pluck("id", &ids).Error
	for _, id := range ids {
		if err == nil && ctx.Err() == nil {
			if err := s.scanArticleMedia(ctx, id); err != nil && s.Logger != nil {
				s.Logger.Warn("documentation media scan failed", "media_id", id, "reason", err.Error())
			}
		}
	}
}

// sweepArticleMedia aborts uploads older than docMediaGrace, deletes media that stayed
// detached that long, and removes objects below docmedia/ that no row references (the
// article was deleted by cascade, or a crash hit between upload and insert). Only keys of
// our own form are touched, and only after attachmentOrphanGrace.
func (s *Server) sweepArticleMedia(ctx context.Context, now time.Time) error {
	store, db := s.Attachments, s.DB.WithContext(ctx)
	var stale []articleMedia
	if err := db.Table(articleMediaTable).Select("id,object_key,upload_id,storage").
		Where("(storage='uploading' AND created_at<?) OR detached_at<?", now.Add(-docMediaGrace), now.Add(-docMediaGrace)).Limit(200).Find(&stale).Error; err != nil {
		return err
	}
	for _, m := range stale {
		var err error
		if m.UploadID != nil {
			err = store.AbortMultipart(ctx, m.ObjectKey, *m.UploadID)
		} else {
			err = store.Delete(ctx, m.ObjectKey)
		}
		if err != nil {
			return err
		}
		if err := db.Table(articleMediaTable).Where("id=?", m.ID).Delete(&articleMedia{}).Error; err != nil {
			return err
		}
	}
	cutoff := now.Add(-attachmentOrphanGrace)
	for token := ""; ; {
		objects, next, err := store.listDir(ctx, store.mediaDir(), token)
		if err != nil {
			return err
		}
		candidates := []string{}
		for _, object := range objects {
			if store.ownsMediaKey(object.Key) && object.LastModified.Before(cutoff) {
				candidates = append(candidates, object.Key)
			}
		}
		if len(candidates) > 0 {
			var known []string
			if err := db.Table(articleMediaTable).Where("object_key IN ?", candidates).Pluck("object_key", &known).Error; err != nil {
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

// articleOrder stores the manual order of the articles in one category folder.
func (s *Server) articleOrder(c fiber.Ctx) error {
	if c.Params("kind") != "articles" {
		return fiber.ErrNotFound
	}
	var input struct {
		Category string  `json:"category"`
		IDs      []int64 `json:"ids"`
	}
	if json.Unmarshal(c.Body(), &input) != nil || len(input.IDs) == 0 || len(input.IDs) > 500 {
		return fiber.NewError(400, "Ungültige Reihenfolge.")
	}
	db := s.DB.WithContext(c.Context())
	return db.Transaction(func(tx *gorm.DB) error {
		q, err := serviceScopeRecords(serviceVisible(tx, c, "articles"), tx, c)
		if err != nil {
			return err
		}
		var visible []int64
		if err := q.Where("id IN ? AND category=?", input.IDs, input.Category).Pluck("id", &visible).Error; err != nil {
			return err
		}
		allowed := map[int64]bool{}
		for _, id := range visible {
			allowed[id] = true
		}
		position := 0
		for _, id := range input.IDs {
			if !allowed[id] {
				continue // other folder or outside the caller's sites
			}
			position++
			if err := tx.Table("go_service_record").Where("id=? AND kind='articles'", id).Update("article_position", position).Error; err != nil {
				return err
			}
			allowed[id] = false
		}
		return c.JSON(fiber.Map{"updated": position})
	})
}
