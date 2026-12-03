package httpapi

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type backupControlLocalSettings struct {
	Revision         int64  `json:"revision"`
	Enabled          bool   `json:"enabled"`
	DestinationPath  string `json:"destination_path"`
	IntervalSeconds  int64  `json:"interval_seconds"`
	UploadAfterLocal bool   `json:"upload_after_local"`
}

type backupControlLocalReport struct {
	ProfileID      string    `json:"profile_id"`
	Revision       int64     `json:"revision"`
	Applied        bool      `json:"applied"`
	Error          string    `json:"error"`
	LastRunID      int64     `json:"last_run_id"`
	LastRunStatus  string    `json:"last_run_status"`
	NextDue        time.Time `json:"next_due"`
	PendingUploads int64     `json:"pending_uploads"`
	UploadedCount  int64     `json:"uploaded_count"`
	CanceledCount  int64     `json:"canceled_count"`
}

type backupControlLocalPlanState struct {
	ProfileID  string                      `json:"profile_id"`
	Settings   *backupControlLocalSettings `json:"settings"`
	Report     *backupControlLocalReport   `json:"report"`
	ReportedAt *time.Time                  `json:"reported_at"`
}

// The shared operation handler has already checked the site, profile and controller identity.
func backupControlLocalPlan(c fiber.Ctx, client *backupControlClient, profile backupControlProfile, id string) error {
	if profile.ID != id {
		return fiber.ErrBadGateway
	}
	if profile.StorageMode != "online" || profile.DestinationPath != "" {
		return fiber.NewError(409, "Lokale Agent-Zeitpläne benötigen ein Online-Profil.")
	}
	var input *struct {
		ExpectedRevision *int64  `json:"expected_revision"`
		Enabled          *bool   `json:"enabled"`
		DestinationPath  *string `json:"destination_path"`
		IntervalSeconds  *int64  `json:"interval_seconds"`
		UploadAfterLocal *bool   `json:"upload_after_local"`
	}
	if c.Method() == "PUT" {
		input = new(struct {
			ExpectedRevision *int64  `json:"expected_revision"`
			Enabled          *bool   `json:"enabled"`
			DestinationPath  *string `json:"destination_path"`
			IntervalSeconds  *int64  `json:"interval_seconds"`
			UploadAfterLocal *bool   `json:"upload_after_local"`
		})
		if err := backupControlDecode(c, input); err != nil {
			return err
		}
		if input.ExpectedRevision == nil || input.Enabled == nil || input.DestinationPath == nil || input.IntervalSeconds == nil || input.UploadAfterLocal == nil {
			return fiber.ErrBadRequest
		}
		if *input.ExpectedRevision < 0 || *input.ExpectedRevision > 2147483647 || len(*input.DestinationPath) > 2048 || strings.ContainsAny(*input.DestinationPath, "\x00\r\n") || !backupControlRestorePath(*input.DestinationPath) || *input.IntervalSeconds < 60 || *input.IntervalSeconds > 31*86400 {
			return fiber.ErrBadRequest
		}
	}
	var body any // a typed nil pointer would be sent as "null"
	if input != nil {
		body = input
	}
	var result backupControlLocalPlanState
	if err := client.call(c.Context(), c.Method(), "/v1/profiles/"+id+"/local-plan", "", body, &result); err != nil {
		return err
	}
	if result.ProfileID != id || (result.Settings != nil && (result.Settings.Revision < 1 || result.Settings.Revision > 2147483647)) {
		return fiber.ErrBadGateway
	}
	if r := result.Report; r != nil && (r.ProfileID != id || r.Revision < 1 || result.Settings == nil || r.Revision > result.Settings.Revision || r.LastRunID < 0 || r.PendingUploads < 0 || r.UploadedCount < 0 || r.CanceledCount < 0 || (r.Applied && r.Error != "")) {
		return fiber.ErrBadGateway
	}
	// Agent errors are operational status, never a channel for returning arbitrary diagnostics.
	if result.Report != nil && result.Report.Error != "" {
		result.Report.Error = "Der Agent konnte diese Konfiguration noch nicht anwenden. Lokale Einrichtung und Agent-Protokoll prüfen."
	}
	return c.JSON(result)
}
