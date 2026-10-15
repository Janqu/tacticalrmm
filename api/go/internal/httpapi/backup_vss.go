package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var backupVSSPath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

func backupVSSProfile(tx *gorm.DB, values map[string]any) error {
	mode, _ := values["vss_mode"].(string)
	if mode == "" || mode == "off" {
		return nil
	}
	if mode != "required" {
		return validationError{"vss_mode": {"Unbekannter VSS-Modus."}}
	}
	var platform string
	if err := tx.Table("agents_agent").Select("plat").Where("id=?", values["agent_id"]).Scan(&platform).Error; err != nil {
		return err
	}
	if platform != "windows" {
		return validationError{"vss_mode": {"Schattenkopien benötigen einen Windows-Agenten."}}
	}
	raw, _ := values["paths"].(json.RawMessage)
	for _, path := range backupList(raw) {
		if !backupVSSPath.MatchString(path) {
			return validationError{"paths": {"VSS benötigt absolute lokale Laufwerkspfade (z. B. C:\\Daten); UNC-Freigaben sind nicht unterstützt."}}
		}
	}
	return nil
}

// The refusal names which of the three causes applies: the message used to ask
// for an agent update even when the agent was current and the Windows edition
// simply has no requester.
func (s *Server) backupRequireVSS(ctx context.Context, agent, mode string) error {
	if mode == "" || mode == "off" {
		return nil
	}
	if mode != "required" || s.NATS == nil {
		return fiber.NewError(409, "VSS ist nicht verfügbar: unbekannter Modus oder Agent-Messaging ist nicht konfiguriert. Kein Rückfall auf Live-Dateien.")
	}
	reply, err := s.NATS.Request(ctx, agent, map[string]any{"func": "backup_capabilities"}, 5*time.Second)
	caps, ok := reply.(map[string]any)
	if err != nil || !ok {
		return fiber.NewError(409, "Der Agent hat die Fähigkeitsabfrage nicht beantwortet: nicht erreichbar oder zu alt für backup_capabilities. Agent prüfen oder aktualisieren; kein Rückfall auf Live-Dateien.")
	}
	if caps["backup_vss"] != true {
		return fiber.NewError(409, "Der Agent meldet keinen VSS-Requester. Auf Windows Server fehlt diskshadow.exe, auf Windows 10/11 Windows PowerShell für Win32_ShadowCopy. Mit windows/vss-readiness.ps1 auf dem Gerät prüfen; kein Rückfall auf Live-Dateien.")
	}
	return nil
}

type backupVSSResult struct {
	Mode      string    `json:"mode"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	Volumes   []struct {
		Volume string `json:"volume"`
		ID     string `json:"id"`
	} `json:"volumes"`
}

func backupVSSResults(raw json.RawMessage) (json.RawMessage, error) {
	var result backupVSSResult
	if len(raw) > 16384 || json.Unmarshal(raw, &result) != nil || result.Mode != "required" || len(result.Volumes) > 26 {
		return nil, errors.New("Ungültiges VSS-Ergebnis.")
	}
	if result.Status != "preparing" && result.Status != "reading" && result.Status != "released" && result.Status != "failed" {
		return nil, errors.New("Ungültiger VSS-Status.")
	}
	if (result.Status == "reading" || result.Status == "released") && (len(result.Volumes) == 0 || result.CreatedAt.IsZero()) {
		return nil, errors.New("VSS-Snapshot-Set fehlt.")
	}
	seen := map[string]bool{}
	for _, v := range result.Volumes {
		if len(v.Volume) != 3 || !backupVSSPath.MatchString(v.Volume) || seen[v.Volume] {
			return nil, errors.New("Ungültiges VSS-Laufwerk.")
		}
		if _, err := uuid.Parse(v.ID); err != nil {
			return nil, errors.New("Ungültige VSS-Snapshot-ID.")
		}
		seen[v.Volume] = true
	}
	return json.Marshal(result)
}
