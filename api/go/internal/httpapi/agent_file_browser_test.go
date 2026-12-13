package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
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
	if out["path"] != "/tmp" || out["parent"] != "/" || len(out["entries"].([]any)) != 1 || out["replace_content"] != false {
		t.Fatalf("body %v", body)
	}
	reply["replace_content"] = true
	if _, body := fileBrowseResponse(reply, nil, ""); body.(fiber.Map)["replace_content"] != true {
		t.Fatal("replace_content capability not passed through")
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
		{http.MethodPut, "/agents/abcdefghijklmnopqrstuvwxyz/files/content/?path=/etc/x"},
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

func TestParseFileChunkIntegrity(t *testing.T) {
	sum := sha256.Sum256([]byte("abc"))
	reply := map[string]any{"name": "file", "size": int64(3), "offset": int64(0), "data_base64": "YWJj", "eof": true, "sha256": hex.EncodeToString(sum[:]), "version": "3:123"}
	if chunk, err := parseFileChunk(reply, 0); err != nil || chunk.Version != "3:123" {
		t.Fatalf("%v %v", chunk, err)
	}
	reply["data_base64"] = "ZGVm"
	if _, err := parseFileChunk(reply, 0); err == nil {
		t.Fatal("corrupt chunk accepted")
	}
	reply["data_base64"] = "YWJj"
	delete(reply, "version")
	if _, err := parseFileChunk(reply, 0); err == nil {
		t.Fatal("missing snapshot version accepted")
	}
}

func TestParseFileChunkRejectsMalformedIntegrityMetadata(t *testing.T) {
	for _, fields := range []map[string]any{{"version": 123, "sha256": 123}, {"version": "", "sha256": ""}, {"version": "3:1"}, {"sha256": strings.Repeat("a", 64)}, {"sha256": nil, "version": nil}} {
		reply := map[string]any{"name": "file", "size": int64(3), "offset": int64(0), "data_base64": "YWJj", "eof": true}
		for key, value := range fields {
			reply[key] = value
		}
		if _, err := parseFileChunk(reply, 0); err == nil {
			t.Fatalf("accepted %#v", fields)
		}
	}
}

func TestFileBrowsePaginationResponse(t *testing.T) {
	reply := map[string]any{"entries": []any{map[string]any{"name": "a"}}, "total": int64(3), "offset": int64(0), "next_offset": int64(1), "has_more": true}
	status, body := fileBrowseResponse(reply, nil, "/tmp")
	if status != 200 || body.(fiber.Map)["total"] != int64(3) {
		t.Fatalf("page: %d %#v", status, body)
	}
	reply["next_offset"] = int64(4)
	if status, _ := fileBrowseResponse(reply, nil, "/tmp"); status != 502 {
		t.Fatal("invalid pagination accepted")
	}
}

func TestLegacyFileBrowseSearchAndPagination(t *testing.T) {
	out := fiber.Map{"entries": []any{map[string]any{"name": "A.txt"}, map[string]any{"name": "b.txt"}, map[string]any{"name": "other.bin"}}}
	pageLegacyFileBrowse(out, "TXT", 1, 1)
	if out["total"] != 2 || out["offset"] != 1 || out["has_more"] != false || out["entries"].([]any)[0].(map[string]any)["name"] != "b.txt" {
		t.Fatalf("legacy page: %#v", out)
	}
	native := fiber.Map{"entries": []any{}, "total": int64(100), "offset": int64(20)}
	pageLegacyFileBrowse(native, "TXT", 1, 1)
	if native["offset"] != int64(20) {
		t.Fatal("native pagination applied twice")
	}
}

func TestUploadResumeMetadata(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	input := fileUploadStart{TransferID: id, Directory: "/tmp", Name: "file", Size: 6}
	if err := validateFileUploadStart(input); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"invalid", "../file", "11111111-1111-4111-8111-111111111111.extra"} {
		input.TransferID = bad
		if err := validateFileUploadStart(input); err == nil {
			t.Fatalf("accepted id %q", bad)
		}
	}
	prefix := strings.Repeat("ab", 32)
	reply := map[string]any{"transfer_id": id, "supports_resume": true, "checksums": true, "offset": int64(3), "prefix_sha256": prefix}
	out, err := fileUploadStartResponse(reply, id, 6, true)
	if err != nil || out["offset"] != int64(3) || out["prefix_sha256"] != prefix || out["supports_resume"] != true {
		t.Fatalf("resume reply: %#v %v", out, err)
	}
	for _, bad := range []any{int64(-1), int64(7), "3", float64(1.5)} {
		reply["offset"] = bad
		if _, err := fileUploadStartResponse(reply, id, 6, true); err == nil {
			t.Fatalf("accepted offset %#v", bad)
		}
	}
	reply["offset"] = int64(3)
	reply["prefix_sha256"] = "bad"
	if _, err := fileUploadStartResponse(reply, id, 6, true); err == nil {
		t.Fatal("invalid prefix accepted")
	}
	legacy := map[string]any{"transfer_id": id}
	if _, err := fileUploadStartResponse(legacy, id, 6, false); err != nil {
		t.Fatalf("legacy broken: %v", err)
	}
	if _, err := fileUploadStartResponse(legacy, id, 6, true); err == nil {
		t.Fatal("legacy resume accepted")
	}
}
