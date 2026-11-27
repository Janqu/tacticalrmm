package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) serviceArticlePreview(c fiber.Ctx) error {
	var input struct {
		SiteID     int64  `json:"site_id"`
		Title      string `json:"title"`
		Body       string `json:"body"`
		BodyFormat string `json:"body_format"`
	}
	if len(c.Body()) > 3*1024*1024 || json.Unmarshal(c.Body(), &input) != nil || input.SiteID < 1 || strings.TrimSpace(input.Title) == "" || utf8.RuneCountInString(input.Title) > 300 || input.BodyFormat != "tiptap" {
		return fiber.NewError(400, "Ungültiges Dokument für die Seitenansicht.")
	}
	var site struct{ ID int64 }
	err := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id").Where("x.id=?", input.SiteID).Take(&site).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "Standort nicht gefunden.")
	}
	if err != nil {
		return err
	}
	record := serviceRecord{Kind: "articles", SiteID: input.SiteID, Title: input.Title, Body: input.Body, BodyFormat: input.BodyFormat}
	if err = validateArticleContent(&record); err != nil {
		return err
	}
	payload, _ := json.Marshal(struct {
		Title      string `json:"title"`
		Body       string `json:"body"`
		BodyFormat string `json:"body_format"`
	}{record.Title, record.Body, record.BodyFormat})
	socket := s.ServiceDesk.DocumentPreviewSocket
	if socket == "" {
		socket = "/run/qdt-document-preview/render.sock"
	}
	ctx, cancel := context.WithTimeout(c.Context(), 22*time.Second)
	defer cancel()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
	}, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 23 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://document-preview/render", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return fiber.NewError(503, "Die Seitenansicht ist momentan nicht verfügbar. Der Artikelentwurf bleibt erhalten.")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return fiber.NewError(503, "Die Seitenansicht ist gerade ausgelastet oder konnte nicht berechnet werden. Bitte erneut versuchen.")
	}
	pdf, err := io.ReadAll(io.LimitReader(response.Body, 12*1024*1024+1))
	if err != nil || len(pdf) > 12*1024*1024 || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		return fiber.NewError(502, "Die Seitenansicht hat kein gültiges PDF geliefert.")
	}
	c.Set("Cache-Control", "no-store, private")
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Disposition", `inline; filename="document-preview.pdf"`)
	c.Set("Content-Type", "application/pdf")
	return c.Send(pdf)
}
