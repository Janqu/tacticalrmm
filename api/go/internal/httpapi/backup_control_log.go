package httpapi

import (
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// What an agent may report; the controller adds the source.
type backupControlEventInput struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
}

type backupControlEvent struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
	Source  string    `json:"source"`
}

// backupControlLogPrivate marks events with paths or databases of the customer, or script
// output. Reading databases of a device needs the same right.
func backupControlLogPrivate(code string) bool {
	return strings.HasSuffix(code, "_path") || strings.HasPrefix(code, "database") || code == "hook_output"
}

func (s *Server) backupControlRunLog(c fiber.Ctx) error {
	client, allowed, err := s.backupControlSiteAgents(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	id, err := strconv.ParseInt(c.Params("run_id"), 10, 64)
	if err != nil || id < 1 {
		return fiber.ErrNotFound
	}
	path := "/v1/runs/" + strconv.FormatInt(id, 10)
	var run backupControlRun
	if err = client.call(c.Context(), "GET", path, "", nil, &run); err != nil {
		return err
	}
	if !backupControlRunAllowed(run, allowed) {
		return fiber.ErrNotFound
	}
	var log struct {
		Events    []backupControlEvent `json:"events"`
		Truncated bool                 `json:"truncated"`
	}
	if err = client.call(c.Context(), "GET", path+"/log", "", nil, &log); err != nil {
		return backupControlOutdated(err, "das Protokoll je Lauf")
	}
	events := []backupControlEvent{}
	for _, e := range log.Events {
		if principal(c).Can("can_restore_backups") || !backupControlLogPrivate(e.Code) {
			events = append(events, e)
		}
	}
	log.Events = events
	return c.JSON(log)
}
