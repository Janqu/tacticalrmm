package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) backupAgentCheckBlobs(c fiber.Ctx) error {
	repoID, _, err := s.backupAgentRepo(c, c.Params("repo"))
	if err != nil {
		return err
	}
	var input struct {
		BlobIDs []string `json:"blob_ids"`
	}
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.NewError(400, "Invalid blob lookup.")
	}
	if len(input.BlobIDs) == 0 || len(input.BlobIDs) > 128 {
		return fiber.NewError(400, "Provide between 1 and 128 blob IDs.")
	}
	for _, id := range input.BlobIDs {
		if !backupBlobPattern.MatchString(id) {
			return fiber.NewError(400, "Invalid blob ID.")
		}
	}
	existing := []string{}
	// The local encrypted object is authoritative. A storage-only object without
	// a local row is uploaded again so the normal write path repairs its index.
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_blob").Where("repo_id = ? AND blob_id IN ? AND size > 0 AND octet_length(content) = size", repoID, input.BlobIDs).Pluck("blob_id", &existing).Error
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"existing": existing})
}

func (s *Server) backupAgentPreviousManifest(c fiber.Ctx) error {
	repoID, user, err := s.backupAgentRepo(c, c.Params("repo"))
	if err != nil {
		return err
	}
	var run struct{ ID int64 }
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_run r").
		Joins("JOIN qdt_backup_profile p ON p.id=r.profile_id").
		Select("r.id").Where("p.repo_id=? AND r.agent_id=? AND r.status='success'", repoID, *user.AgentID).
		Order("r.created_at DESC,r.id DESC").Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "No previous backup.")
	}
	if err != nil {
		return err
	}
	return s.backupDownloadManifest(c, run.ID)
}
