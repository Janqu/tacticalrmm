package httpapi

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type articleRevision struct {
	RecordID   int64           `json:"record_id"`
	Version    int64           `json:"version"`
	Title      string          `json:"title"`
	BodyFormat string          `json:"body_format"`
	Body       string          `json:"body,omitempty"`
	Category   string          `json:"category"`
	Tags       json.RawMessage `json:"tags" gorm:"type:jsonb"`
	EditedBy   string          `json:"edited_by"`
	SavedAt    time.Time       `json:"saved_at"`
}

func saveArticleRevision(tx *gorm.DB, r serviceRecord, editor string) error {
	if r.Kind != "articles" {
		return nil
	}
	revision := articleRevision{RecordID: r.ID, Version: r.Version, Title: r.Title, Body: r.Body, BodyFormat: r.BodyFormat, Category: r.Category, Tags: r.Tags, EditedBy: editor, SavedAt: r.UpdatedAt}
	return tx.Table("go_service_article_revision").Clauses(clause.OnConflict{DoNothing: true}).Create(&revision).Error
}

func articleTagQuery(q *gorm.DB, c fiber.Ctx) (*gorm.DB, error) {
	tag := strings.ToLower(strings.TrimSpace(c.Query("tag")))
	if tag == "" {
		return q, nil
	}
	if !serviceTagPattern.MatchString(tag) {
		return q, fiber.NewError(400, "Ungültiges Schlagwort.")
	}
	encoded, _ := json.Marshal([]string{tag})
	return q.Where("tags @> ?::jsonb", string(encoded)), nil
}

func (s *Server) serviceArticleRevisions(c fiber.Ctx) error {
	if c.Params("kind") != "articles" {
		return fiber.NewError(404, "Not found.")
	}
	db := s.DB.WithContext(c.Context())
	r, err := serviceLoad(db, c, false)
	if err != nil {
		return err
	}
	page, err := strconv.Atoi(c.Query("page", "1"))
	if err != nil || page < 1 || page > 100000 {
		return fiber.NewError(400, "Invalid page.")
	}
	rows := []articleRevision{}
	if err = db.Table("go_service_article_revision").Select("record_id,version,title,category,tags,edited_by,saved_at").Where("record_id=?", r.ID).Order("version DESC").Offset((page - 1) * 30).Limit(31).Find(&rows).Error; err != nil {
		return err
	}
	more := len(rows) > 30
	if more {
		rows = rows[:30]
	}
	return c.JSON(fiber.Map{"results": rows, "has_more": more, "current_version": r.Version})
}

func (s *Server) serviceArticleRevision(c fiber.Ctx) error {
	if c.Params("kind") != "articles" {
		return fiber.NewError(404, "Not found.")
	}
	db := s.DB.WithContext(c.Context())
	r, err := serviceLoad(db, c, false)
	if err != nil {
		return err
	}
	version, err := strconv.ParseInt(c.Params("revision"), 10, 64)
	if err != nil || version < 1 {
		return fiber.NewError(400, "Ungültige Version.")
	}
	var revision articleRevision
	err = db.Table("go_service_article_revision").Where("record_id=? AND version=?", r.ID, version).Take(&revision).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "Version nicht gefunden.")
	}
	if err != nil {
		return err
	}
	return c.JSON(revision)
}
