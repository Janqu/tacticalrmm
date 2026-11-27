package httpapi

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Every portal article read uses this predicate, including direct ID access.
func portalArticleVisible(db *gorm.DB, clientID int64) *gorm.DB {
	return db.Table("go_service_record r").Where("r.kind='articles' AND r.portal_visible AND r.portal_client_ids @> jsonb_build_array(?::bigint)", clientID).
		Where(`(r.article_software_name='' OR EXISTS (
			SELECT 1 FROM clients_site site
			JOIN agents_agent agent ON agent.site_id=site.id
			JOIN software_installedsoftware inventory ON inventory.agent_id=agent.id
			CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(inventory.software)='array' THEN inventory.software ELSE '[]'::jsonb END) AS item(value)
			WHERE site.client_id=? AND lower(item.value->>'name')=lower(r.article_software_name)
		))`, clientID)
}

func (s *Server) portalArticleList(c fiber.Ctx) error {
	page, err := strconv.Atoi(c.Query("page", "1"))
	if err != nil || page < 1 || page > 10000 {
		return fiber.NewError(400, "Ungültige Seite.")
	}
	search := strings.TrimSpace(c.Query("search"))
	if utf8.RuneCountInString(search) > 200 {
		return fiber.NewError(400, "Suche zu lang.")
	}
	q := portalArticleVisible(s.DB.WithContext(c.Context()), portalContact(c).ClientID)
	if search != "" {
		q = q.Where("strpos(lower(r.title || chr(10) || r.category || chr(10) || CASE WHEN r.body_format='tiptap' THEN coalesce(r.body_text,'') ELSE r.body END),lower(?))>0", search)
	}
	rows := []struct {
		ID       int64  `json:"id"`
		Title    string `json:"title"`
		Category string `json:"category"`
		Excerpt  string `json:"excerpt"`
	}{}
	if err := q.Select("r.id,r.title,r.category,left(CASE WHEN r.body_format='tiptap' THEN coalesce(r.body_text,'') ELSE r.body END,240) AS excerpt").Order("r.updated_at DESC,r.id DESC").Offset((page - 1) * 50).Limit(51).Find(&rows).Error; err != nil {
		return err
	}
	more := len(rows) > 50
	if more {
		rows = rows[:50]
	}
	return c.JSON(fiber.Map{"results": rows, "has_more": more})
}

func (s *Server) portalArticleDetail(c fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Params("pk"), 10, 64)
	if err != nil || id < 1 {
		return fiber.NewError(404, "Not found.")
	}
	row := struct {
		ID       int64  `json:"id"`
		Title    string `json:"title"`
		Category string `json:"category"`
		Body     string `json:"body"`
	}{}
	err = portalArticleVisible(s.DB.WithContext(c.Context()), portalContact(c).ClientID).
		Where("r.id=?", id).
		Select("r.id,r.title,r.category,CASE WHEN r.body_format='tiptap' THEN coalesce(r.body_text,'') ELSE r.body END AS body").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "Not found.")
	}
	if err != nil {
		return err
	}
	return c.JSON(row)
}
