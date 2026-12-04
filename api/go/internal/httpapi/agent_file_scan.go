package httpapi

import (
	"context"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/gofiber/fiber/v3"
)

// Remote-control file transfers stream through the API. Files up to the scanner limit
// are checked: uploads are buffered until "finish" (the agent only commits the staged
// file then), downloads are read completely before the first byte goes to the browser.
// Larger, resumed or interrupted transfers pass unscanned, marked with X-QDT-Scan.

// ponytail: at most four buffered uploads (4 × scanner limit of RAM); more pass unscanned.
const fileScanMaxTracked = 4

type uploadScan struct {
	agentID string
	name    string
	data    []byte
	size    int64
	broken  bool
	expires time.Time
}

func (s *Server) trackUploadScan(transferID, agentID, name string, size int64) {
	if !s.Scanner.Configured() || size <= 0 || size > s.Scanner.Limit() {
		return
	}
	state := s.state()
	state.uploadScanMu.Lock()
	defer state.uploadScanMu.Unlock()
	now := time.Now()
	for id, scan := range state.uploadScans {
		if now.After(scan.expires) {
			delete(state.uploadScans, id)
		}
	}
	if len(state.uploadScans) < fileScanMaxTracked {
		state.uploadScans[transferID] = &uploadScan{agentID: agentID, name: name, data: make([]byte, 0, size), size: size, expires: now.Add(time.Hour)}
	}
}

func (s *Server) recordUploadChunk(transferID, agentID string, offset int64, chunk []byte) {
	state := s.state()
	state.uploadScanMu.Lock()
	defer state.uploadScanMu.Unlock()
	scan := state.uploadScans[transferID]
	if scan == nil || scan.agentID != agentID || scan.broken {
		return
	}
	switch end := offset + int64(len(chunk)); {
	case end <= int64(len(scan.data)): // retried chunk the agent already acknowledged
	case offset == int64(len(scan.data)) && end <= scan.size:
		scan.data = append(scan.data, chunk...)
	default:
		scan.broken, scan.data = true, nil
	}
}

func (s *Server) takeUploadScan(transferID, agentID string) *uploadScan {
	state := s.state()
	state.uploadScanMu.Lock()
	defer state.uploadScanMu.Unlock()
	scan := state.uploadScans[transferID]
	delete(state.uploadScans, transferID)
	if scan == nil || scan.agentID != agentID || scan.broken || int64(len(scan.data)) != scan.size {
		return nil
	}
	return scan
}

// scanRemoteFile returns a 403 for infected content and records the event.
func (s *Server) scanRemoteFile(c fiber.Ctx, actor, agentID, hostname, name, direction string, data []byte) error {
	verdict := s.Scanner.Scan(c.Context(), data)
	c.Set("X-QDT-Scan", verdict.Status)
	if verdict.Status != avscan.Infected {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := audit.Write(s.DB.WithContext(ctx), audit.Entry{Username: actor, Agent: &hostname, AgentID: &agentID, Action: "virus_found", ObjectType: "agent",
		Message: "Infected remote file transfer blocked (" + direction + ")", AfterValue: map[string]any{"name": name, "signature": verdict.Signature, "direction": direction}}); err != nil {
		return err
	}
	return fiber.NewError(403, "Virus gefunden: "+verdict.Signature+". Die Übertragung wurde abgebrochen.")
}
