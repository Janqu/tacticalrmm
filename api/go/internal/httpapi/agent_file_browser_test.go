package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
)

func TestFileBrowseResponse(t *testing.T) {
	reply := map[string]any{
		"path":    "/tmp",
		"parent":  "/",
		"entries": []any{map[string]any{"name": "x", "path": "/tmp/x", "type": "file"}},
	}
	status, body := fileBrowseResponse(reply, nil, "")
	if status != 200 {
		t.Fatalf("status %d body %v", status, body)
	}
	out := body.(fiber.Map)
	if out["path"] != "/tmp" || out["parent"] != "/" || len(out["entries"].([]any)) != 1 {
		t.Fatalf("body %v", body)
	}

	for _, bad := range []any{"ok", map[string]any{}, map[string]any{"entries": []any{"bad"}}} {
		if status, _ := fileBrowseResponse(bad, nil, ""); status != 502 {
			t.Fatalf("bad response %v status %d", bad, status)
		}
	}
	if status, body := fileBrowseResponse(nil, agentbus.ErrTimeout, ""); status != 400 || body != "Unable to contact the agent" {
		t.Fatalf("timeout %d %v", status, body)
	}
	if status, _ := fileBrowseResponse(nil, errors.New("boom"), ""); status != 502 {
		t.Fatalf("transport status %d", status)
	}
}

func TestFileDownloadTicketIsBoundAndSingleUse(t *testing.T) {
	s := &Server{}
	now := time.Now()
	ticket := fileDownloadTicket{ID: "ticket", AgentID: "agent-a", Path: "/secret", ExpiresAt: now.Add(time.Minute)}
	if !s.storeFileDownload(ticket, now) {
		t.Fatal("ticket not stored")
	}
	if _, ok := s.claimFileDownload(ticket.ID, "agent-b", now); ok {
		t.Fatal("ticket accepted for another agent")
	}
	if _, ok := s.claimFileDownload(ticket.ID, "agent-a", now); ok {
		t.Fatal("failed claim did not consume ticket")
	}
	ticket.ID = "expired"
	ticket.ExpiresAt = now.Add(-time.Second)
	s.state().downloads[ticket.ID] = ticket
	if _, ok := s.claimFileDownload(ticket.ID, ticket.AgentID, now); ok {
		t.Fatal("expired ticket accepted")
	}
}

func TestValidateFileUploadStart(t *testing.T) {
	valid := fileUploadStart{Directory: `C:\Temp`, Name: "archive.bin", Size: fileUploadMaxBytes, SHA256: strings.Repeat("ab", 32)}
	if err := validateFileUploadStart(valid); err != nil {
		t.Fatal(err)
	}
	valid.SHA256 = ""
	if err := validateFileUploadStart(valid); err != nil {
		t.Fatalf("optional digest rejected: %v", err)
	}
	for _, bad := range []fileUploadStart{
		{Directory: "", Name: "file", SHA256: strings.Repeat("ab", 32)},
		{Directory: "/tmp", Name: "../file", SHA256: strings.Repeat("ab", 32)},
		{Directory: "/tmp", Name: "file", Size: fileUploadMaxBytes + 1, SHA256: strings.Repeat("ab", 32)},
		{Directory: "/tmp", Name: "file", SHA256: "invalid"},
	} {
		if err := validateFileUploadStart(bad); err == nil {
			t.Fatalf("invalid upload accepted: %#v", bad)
		}
	}
}

func TestFileTransferReply(t *testing.T) {
	for _, reply := range []any{"ok", map[string]any{"ok": true}, map[string]any{"status": "ok"}} {
		if err := fileTransferReply(reply, nil, "upload failed"); err != nil {
			t.Fatalf("valid reply %#v rejected: %v", reply, err)
		}
	}
	for _, reply := range []any{nil, "unexpected", map[string]any{}, map[string]any{"error": "disk full"}} {
		if err := fileTransferReply(reply, nil, "upload failed"); err == nil {
			t.Fatalf("invalid reply %#v accepted", reply)
		}
	}
}

func TestParseFileChunk(t *testing.T) {
	reply := map[string]any{"name": "file.bin", "size": int64(3), "offset": int64(0), "data_base64": "YWJj", "eof": true}
	chunk, err := parseFileChunk(reply, 0)
	if err != nil || chunk.Name != "file.bin" || chunk.Size != 3 || string(chunk.Data) != "abc" {
		t.Fatalf("valid chunk rejected: %#v %v", chunk, err)
	}
	for _, mutate := range []func(map[string]any){
		func(v map[string]any) { v["offset"] = int64(1) },
		func(v map[string]any) { v["eof"] = false },
		func(v map[string]any) { v["data_base64"] = "%%%" },
		func(v map[string]any) { v["size"] = int64(2) },
	} {
		bad := map[string]any{}
		for key, value := range reply {
			bad[key] = value
		}
		mutate(bad)
		if _, err := parseFileChunk(bad, 0); err == nil {
			t.Fatalf("invalid chunk accepted: %#v", bad)
		}
	}
}

func TestAgentFilePathAndNameValidation(t *testing.T) {
	for _, path := range []string{"/tmp", `C:\\Temp`, strings.Repeat("x", 1000)} {
		if !validAgentFilePath(path) {
			t.Fatalf("valid path rejected: %q", path)
		}
	}
	for _, path := range []string{"", "bad\x00path", strings.Repeat("x", 1001)} {
		if validAgentFilePath(path) {
			t.Fatalf("invalid path accepted: %q", path)
		}
	}
	for _, name := range []string{"file.txt", "folder", strings.Repeat("x", 255)} {
		if !validAgentFileName(name) {
			t.Fatalf("valid name rejected: %q", name)
		}
	}
	for _, name := range []string{"", ".", "..", "a/b", `a\b`, "bad\x00name", strings.Repeat("x", 256)} {
		if validAgentFileName(name) {
			t.Fatalf("invalid name accepted: %q", name)
		}
	}
}

func TestAgentFileMutationRoutesRejectAnonymous(t *testing.T) {
	app := New(nil, nil, Config{})
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/agents/abcdefghijklmnopqrstuvwxyz/files/mkdir/"},
		{http.MethodPatch, "/agents/abcdefghijklmnopqrstuvwxyz/files/entry/"},
		{http.MethodDelete, "/agents/abcdefghijklmnopqrstuvwxyz/files/entry/"},
	} {
		req := httptestRequest(tc.path)
		req.Method = tc.method
		res, err := app.Test(req)
		if err != nil || res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s: status=%d err=%v", tc.method, tc.path, res.StatusCode, err)
		}
	}
}

func TestFileReadResponse(t *testing.T) {
	status, name, content, body := fileReadResponse(map[string]any{"name": "note.txt", "data_base64": "aGVsbG8="}, nil)
	if status != 200 || name != "note.txt" || string(content) != "hello" || body != nil {
		t.Fatalf("download response %d %q %q %#v", status, name, content, body)
	}
	status, _, _, body = fileReadResponse(map[string]any{"error": "file too large"}, nil)
	if status != 400 || body != "File download failed: file too large" {
		t.Fatalf("agent error %d %#v", status, body)
	}
	for _, bad := range []any{"ok", map[string]any{"name": "x"}, map[string]any{"name": "x", "data_base64": "%%%"}} {
		if status, _, _, _ := fileReadResponse(bad, nil); status != 502 {
			t.Fatalf("bad response %v status %d", bad, status)
		}
	}
	if status, _, _, body := fileReadResponse(nil, agentbus.ErrTimeout); status != 400 || body != "Unable to contact the agent" {
		t.Fatalf("timeout %d %#v", status, body)
	}
}
