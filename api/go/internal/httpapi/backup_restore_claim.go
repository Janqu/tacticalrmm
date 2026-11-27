package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// The agent row serializes claims across API servers; ambiguous dispatch stays active.
func claimRestoreOperation(tx *gorm.DB, runID, targetID int64, operation string, request backupRestoreRequest) (int64, bool, error) {
	if _, err := readRow(tx, "agents_agent", targetID, true); err != nil {
		return 0, false, err
	}
	if request.Source == "" {
		request.Source = "primary"
	}
	if len(request.Paths) == 0 {
		request.Paths = nil
	}
	data, err := json.Marshal(struct {
		Run, Target                    int64
		Operation, Source, Destination string
		Paths                          []string
	}{runID, targetID, operation, request.Source, request.Destination, request.Paths})
	if err != nil {
		return 0, false, err
	}
	digest := sha256.Sum256(data)
	hash := hex.EncodeToString(digest[:])
	var active []struct {
		ID          int64
		RequestHash string
	}
	if err := tx.Table("qdt_backup_restore").Select("id,request_hash").Where("agent_id=? AND operation=? AND status IN ('queued','running')", targetID, operation).Order("id").Find(&active).Error; err != nil {
		return 0, false, err
	}
	for _, row := range active {
		if row.RequestHash == hash {
			return row.ID, true, nil
		}
	}
	if len(active) > 0 {
		return 0, false, fiber.NewError(409, "Auf diesem Zielgerät besteht bereits ein aktiver oder unbestätigter Auftrag dieser Art.")
	}
	var id int64
	err = tx.Raw(`INSERT INTO qdt_backup_restore(run_id,agent_id,destination,operation,source,request_hash) VALUES(?,?,?,?,?,?) RETURNING id`, runID, targetID, request.Destination, operation, request.Source, hash).Scan(&id).Error
	return id, false, err
}
