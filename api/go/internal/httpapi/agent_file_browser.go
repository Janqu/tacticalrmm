package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

const (
	fileTransferChunkBytes = 256 << 10
	fileUploadMaxBytes     = int64(10 << 30)
	fileDownloadTicketTTL  = time.Minute
	fileDownloadMaxTickets = 4096
)

type fileDownloadTicket struct {
	ID, AgentID, Path, Hostname, Username, TokenDigest string
	UserID                                             int64
	ExpiresAt                                          time.Time
}

func (s *Server) registerAgentFileBrowser(app *fiber.App) {
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/agents/:agent_id/files/", s.authenticate, require("can_use_mesh"), s.agentFileBrowser)
	app.Get("/agents/:agent_id/files/download/", s.authenticate, require("can_use_mesh"), s.agentFileDownload)
	app.Post("/agents/:agent_id/files/download/", s.tokenAuthentication, require("can_use_mesh"), s.createAgentFileDownload)
	app.Get("/agents/:agent_id/files/download/:ticket_id/", s.claimAgentFileDownload)
	app.Post("/agents/:agent_id/files/upload/start/", s.authenticate, require("can_use_mesh"), require("can_send_cmd"), s.remoteAccessConsent, s.startAgentFileUpload)
	app.Put("/agents/:agent_id/files/upload/:transfer_id/chunk/", s.authenticate, require("can_use_mesh"), require("can_send_cmd"), s.remoteAccessConsent, s.writeAgentFileUpload)
	app.Post("/agents/:agent_id/files/upload/:transfer_id/finish/", s.authenticate, require("can_use_mesh"), require("can_send_cmd"), s.remoteAccessConsent, s.finishAgentFileUpload)
	app.Delete("/agents/:agent_id/files/upload/:transfer_id/", s.authenticate, require("can_use_mesh"), require("can_send_cmd"), s.abortAgentFileUpload)
	app.Post("/agents/:agent_id/files/mkdir/", s.authenticate, require("can_use_mesh"), require("can_send_cmd"), s.remoteAccessConsent, s.agentFileMkdir)
	app.Patch("/agents/:agent_id/files/entry/", s.authenticate, require("can_use_mesh"), require("can_send_cmd"), s.remoteAccessConsent, s.agentFileRename)
	app.Delete("/agents/:agent_id/files/entry/", s.authenticate, require("can_use_mesh"), require("can_send_cmd"), s.remoteAccessConsent, s.agentFileDelete)
	app.Put("/agents/:agent_id/files/content/", s.authenticate, require("can_use_mesh"), require("can_send_cmd"), s.remoteAccessConsent, s.replaceAgentFileContent)
}

// remoteAccessConsent sperrt Wege ohne Rückfrage am Gerät (Dateimanager), solange für
// das Gerät eine Einwilligung vorgeschrieben ist; Abbrechen eines Uploads bleibt möglich.
// Das Standortrecht wird vorher geprüft, damit Fremde die Einstellung nicht erfragen können.
func (s *Server) remoteAccessConsent(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return err
	}
	return c.Next()
}

// fileAgent is commandAgent plus the remote-consent gate: the file browser does
// not enforce consent at the device, so it is refused while consent is required.
func (s *Server) fileAgent(c fiber.Ctx) (string, string, error) {
	id, hostname, err := s.commandAgent(c)
	if err != nil {
		return "", "", err
	}
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return "", "", err
	}
	return id, hostname, nil
}

func (s *Server) agentFileBrowser(c fiber.Ctx) error {
	id, _, err := s.fileAgent(c)
	if err != nil {
		return err
	}
	path, _ := lastQuery(c, "path")
	if len(path) > 1000 || strings.ContainsRune(path, 0) {
		return validationError{"path": {"A valid path is required."}}
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	payload := map[string]string{"path": path}
	for _, key := range []string{"query", "offset", "limit"} {
		if value, present := lastQuery(c, key); present {
			payload[key] = value
		}
	}
	query := payload["query"]
	if len(query) > 256 || !utf8.ValidString(query) || strings.ContainsRune(query, 0) {
		return validationError{"query": {"A valid search query is required."}}
	}
	offset, limit := 0, 0
	for key, target := range map[string]*int{"offset": &offset, "limit": &limit} {
		if raw := payload[key]; raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || (key == "limit" && (n < 1 || n > 1000)) {
				return validationError{key: {"Invalid pagination."}}
			}
			*target = n
		}
	}
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "file_browse", "payload": payload}, 15*time.Second)
	status, body := fileBrowseResponse(reply, err, path)
	if status == 200 {
		pageLegacyFileBrowse(body.(fiber.Map), query, offset, limit)
	}
	return c.Status(status).JSON(body)
}

func (s *Server) agentFileDownload(c fiber.Ctx) error {
	id, hostname, err := s.fileAgent(c)
	if err != nil {
		return err
	}
	path, _ := lastQuery(c, "path")
	path = strings.TrimSpace(path)
	if path == "" || len(path) > 1000 || strings.ContainsRune(path, 0) {
		return validationError{"path": {"A valid path is required."}}
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "file_read", "payload": map[string]string{"path": path}}, 15*time.Second)
	status, name, content, body := fileReadResponse(reply, err)
	if status != 200 {
		return c.Status(status).JSON(body)
	}
	if err := s.scanRemoteFile(c, principal(c).User.Username, id, hostname, filepath.Base(name), "download", content); err != nil {
		return err
	}
	c.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(name)}))
	return c.Send(content)
}

func (s *Server) createAgentFileDownload(c fiber.Ctx) error {
	id, hostname, err := s.fileAgent(c)
	if err != nil {
		return err
	}
	var input struct {
		Path string `json:"path"`
	}
	if err := c.Bind().JSON(&input); err != nil {
		return validationError{"path": {"A valid path is required."}}
	}
	input.Path = strings.TrimSpace(input.Path)
	if input.Path == "" || len(input.Path) > 1000 || strings.ContainsRune(input.Path, 0) {
		return validationError{"path": {"A valid path is required."}}
	}
	p := principal(c)
	if p.Token == nil {
		return errForbidden()
	}
	ticket := fileDownloadTicket{ID: uuid.NewString(), AgentID: id, Path: input.Path, Hostname: hostname,
		Username: p.User.Username, UserID: p.User.ID, TokenDigest: p.Token.Digest, ExpiresAt: time.Now().Add(fileDownloadTicketTTL)}
	if !s.storeFileDownload(ticket, time.Now()) {
		return fiber.NewError(429, "Too many pending file downloads.")
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(fiber.Map{"url": "/agents/" + url.PathEscape(id) + "/files/download/" + ticket.ID + "/", "expires_at": ticket.ExpiresAt.UTC().Format(time.RFC3339)})
}

func (s *Server) storeFileDownload(ticket fileDownloadTicket, now time.Time) bool {
	state := s.state()
	state.downloadsMu.Lock()
	defer state.downloadsMu.Unlock()
	userPending, agentPending := 0, 0
	for id, existing := range state.downloads {
		if !existing.ExpiresAt.After(now) {
			delete(state.downloads, id)
			continue
		}
		if existing.UserID == ticket.UserID {
			userPending++
		}
		if existing.AgentID == ticket.AgentID {
			agentPending++
		}
	}
	if len(state.downloads) >= fileDownloadMaxTickets || userPending >= 8 || agentPending >= 4 {
		return false
	}
	state.downloads[ticket.ID] = ticket
	return true
}

func (s *Server) claimFileDownload(id, agentID string, now time.Time) (fileDownloadTicket, bool) {
	state := s.state()
	state.downloadsMu.Lock()
	defer state.downloadsMu.Unlock()
	ticket, ok := state.downloads[id]
	if ok {
		delete(state.downloads, id)
	}
	return ticket, ok && ticket.AgentID == agentID && ticket.ExpiresAt.After(now)
}

func (s *Server) claimAgentFileDownload(c fiber.Ctx) error {
	agentID, err := agentID(c)
	if err != nil {
		return err
	}
	ticketID := c.Params("ticket_id")
	if _, err := uuid.Parse(ticketID); err != nil {
		return errForbidden()
	}
	ticket, ok := s.claimFileDownload(ticketID, agentID, time.Now())
	if !ok {
		return errForbidden()
	}
	bound := remoteSessionTicket{AgentID: ticket.AgentID, Hostname: ticket.Hostname, Username: ticket.Username,
		UserID: ticket.UserID, TokenDigest: ticket.TokenDigest}
	if _, err := s.remoteSessionPrincipal(c.Context(), bound, time.Now()); err != nil {
		return errForbidden()
	}
	// Consent may have become mandatory since the ticket was issued.
	if err := s.requireNoRemoteConsent(c.Context(), ticket.AgentID); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	first, err := requestFileChunk(c.Context(), s.NATS, ticket.AgentID, ticket.Path, 0, "")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	reader := &agentFileReader{ctx: ctx, cancel: cancel, nats: s.NATS, agentID: ticket.AgentID, path: ticket.Path,
		size: first.Size, version: first.Version, offset: int64(len(first.Data)), pending: first.Data}
	var scanned []byte
	if s.Scanner.Configured() && first.Size <= s.Scanner.Limit() {
		scanned, err = io.ReadAll(io.LimitReader(reader, first.Size+1))
		reader.Close()
		if err != nil || int64(len(scanned)) != first.Size {
			return fiber.NewError(502, "Die Datei konnte nicht vollständig vom Gerät gelesen werden.")
		}
		if err := s.scanRemoteFile(c, ticket.Username, ticket.AgentID, ticket.Hostname, filepath.Base(first.Name), "download", scanned); err != nil {
			return err
		}
	} else {
		c.Set("X-QDT-Scan", avscan.TooLarge)
	}
	c.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(first.Name)}))
	c.Set("Content-Type", "application/octet-stream")
	c.Set("Cache-Control", "no-store")
	c.Set("Referrer-Policy", "no-referrer")
	if scanned != nil {
		return c.Send(scanned)
	}
	if first.Size <= int64(^uint(0)>>1) {
		return c.SendStream(reader, int(first.Size))
	}
	c.Set("Content-Length", strconv.FormatInt(first.Size, 10))
	return c.SendStream(reader)
}

type fileChunk struct {
	Version string
	Name    string
	Size    int64
	Data    []byte
}

func requestFileChunk(ctx context.Context, bus *agentbus.Client, agentID, path string, offset int64, version string) (fileChunk, error) {
	reply, err := bus.Request(ctx, agentID, map[string]any{"func": "file_read_chunk", "payload": map[string]string{
		"path": path, "offset": strconv.FormatInt(offset, 10), "limit": strconv.Itoa(fileTransferChunkBytes), "version": version,
	}}, 30*time.Second)
	if errors.Is(err, agentbus.ErrTimeout) || errors.Is(err, agentbus.ErrUnavailable) {
		return fileChunk{}, fiber.NewError(400, "Unable to contact the agent")
	}
	if err != nil {
		return fileChunk{}, fiber.NewError(502, "Invalid response from the agent.")
	}
	return parseFileChunk(reply, offset)
}

func parseFileChunk(reply any, offset int64) (fileChunk, error) {
	data, ok := reply.(map[string]any)
	if !ok {
		return fileChunk{}, fiber.NewError(502, "Invalid response from the agent.")
	}
	if failure, present := data["error"]; present {
		return fileChunk{}, fiber.NewError(400, "File download failed: "+pyStr(failure))
	}
	name := strings.TrimSpace(pyStr(data["name"]))
	size, sizeOK := wireInt64(data["size"])
	replyOffset, offsetOK := wireInt64(data["offset"])
	eof, eofOK := data["eof"].(bool)
	encoded, encodedOK := data["data_base64"].(string)
	content, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if name == "" || name == "None" || !sizeOK || size < 0 || !offsetOK || replyOffset != offset || !eofOK || eof != (offset+int64(len(content)) == size) || !encodedOK || decodeErr != nil || len(content) > fileTransferChunkBytes || offset > size || int64(len(content)) > size-offset || offset < size && len(content) == 0 {
		return fileChunk{}, fiber.NewError(502, "Invalid response from the agent.")
	}
	versionValue, hasVersion := data["version"]
	digestValue, hasDigest := data["sha256"]
	version, versionOK := versionValue.(string)
	digest, digestOK := digestValue.(string)
	if hasVersion || hasDigest {
		sum := sha256.Sum256(content)
		if !versionOK || !digestOK || len(version) > 100 || version == "" || digest != hex.EncodeToString(sum[:]) {
			return fileChunk{}, fiber.NewError(502, "File download checksum or version is invalid.")
		}
	}
	return fileChunk{Name: name, Version: version, Size: size, Data: content}, nil
}

func wireInt64(value any) (int64, bool) {
	switch n := value.(type) {
	case int64:
		return n, true
	case uint64:
		if n <= uint64(^uint64(0)>>1) {
			return int64(n), true
		}
	case float64:
		if n >= 0 && n <= float64(^uint64(0)>>1) && n == float64(int64(n)) {
			return int64(n), true
		}
	}
	return 0, false
}

type agentFileReader struct {
	ctx               context.Context
	cancel            context.CancelFunc
	nats              *agentbus.Client
	agentID, path     string
	version           string
	size, offset      int64
	pending           []byte
	terminalReadError error
}

func (r *agentFileReader) Read(p []byte) (int, error) {
	if len(r.pending) == 0 && r.offset < r.size && r.terminalReadError == nil {
		chunk, err := requestFileChunk(r.ctx, r.nats, r.agentID, r.path, r.offset, r.version)
		if err != nil {
			r.terminalReadError = err
		} else if chunk.Size != r.size || chunk.Version != r.version {
			r.terminalReadError = errors.New("remote file changed during download")
		} else {
			r.pending = chunk.Data
			r.offset += int64(len(chunk.Data))
		}
	}
	if len(r.pending) > 0 {
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	if r.terminalReadError != nil {
		r.cancel()
		return 0, r.terminalReadError
	}
	r.cancel()
	return 0, io.EOF
}

func (r *agentFileReader) Close() error { r.cancel(); return nil }

type fileUploadStart struct {
	TransferID string `json:"transfer_id"`
	Directory  string `json:"directory"`
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
}

func (s *Server) startAgentFileUpload(c fiber.Ctx) error {
	id, hostname, err := s.fileAgent(c)
	if err != nil {
		return err
	}
	var input fileUploadStart
	if err := c.Bind().JSON(&input); err != nil {
		return validationError{"detail": {"Invalid upload metadata."}}
	}
	input.Directory, input.Name, input.SHA256 = strings.TrimSpace(input.Directory), strings.TrimSpace(input.Name), strings.ToLower(strings.TrimSpace(input.SHA256))
	if err := validateFileUploadStart(input); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	transferID := input.TransferID
	if transferID == "" {
		transferID = uuid.NewString()
	}
	actor := principal(c).User.Username
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: actor, Agent: &hostname, AgentID: &id,
		Action: "file_upload", ObjectType: "agent", Message: actor + " started a file upload to " + hostname + ".",
		AfterValue: map[string]any{"directory": input.Directory, "name": input.Name, "size": input.Size, "sha256": input.SHA256, "transfer_id": transferID}, DebugInfo: map[string]any{"ip": clientIP(c)}}); err != nil {
		return err
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "file_write_start", "payload": map[string]string{
		"directory": input.Directory, "name": input.Name, "size": strconv.FormatInt(input.Size, 10), "sha256": input.SHA256, "transfer_id": transferID,
	}}, 15*time.Second)
	if err := fileTransferReply(reply, requestErr, "File upload failed"); err != nil {
		return err
	}
	body, err := fileUploadStartResponse(reply, transferID, input.Size, input.TransferID != "")
	if err != nil {
		return err
	}
	if offset, _ := body["offset"].(int64); offset == 0 {
		s.trackUploadScan(transferID, id, input.Name, input.Size)
	}
	return c.Status(fiber.StatusCreated).JSON(body)
}

func validateFileUploadStart(input fileUploadStart) error {
	if input.TransferID != "" {
		if parsed, err := uuid.Parse(input.TransferID); err != nil || parsed.String() != input.TransferID {
			return validationError{"transfer_id": {"A valid transfer id is required."}}
		}
	}
	if !validAgentFilePath(input.Directory) {
		return validationError{"directory": {"A valid directory is required."}}
	}
	if !validAgentFileName(input.Name) {
		return validationError{"name": {"A valid file name is required."}}
	}
	if input.Size < 0 || input.Size > fileUploadMaxBytes {
		return validationError{"size": {"File size must not exceed 10 GiB."}}
	}
	if input.SHA256 != "" {
		digest, err := hex.DecodeString(input.SHA256)
		if err != nil || len(digest) != 32 {
			return validationError{"sha256": {"A valid SHA-256 digest is required."}}
		}
	}
	return nil
}

func validAgentFilePath(path string) bool {
	return path != "" && len(path) <= 1000 && !strings.ContainsRune(path, 0)
}

func validAgentFileName(name string) bool {
	return name != "" && len(name) <= 255 && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

func fileTransferID(c fiber.Ctx) (string, error) {
	id := strings.TrimSpace(c.Params("transfer_id"))
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != strings.ToLower(id) {
		return "", validationError{"transfer_id": {"A valid transfer id is required."}}
	}
	return id, nil
}

func (s *Server) writeAgentFileUpload(c fiber.Ctx) error {
	id, _, err := s.fileAgent(c)
	if err != nil {
		return err
	}
	transferID, err := fileTransferID(c)
	if err != nil {
		return err
	}
	body := c.Body()
	if len(body) == 0 || len(body) > fileTransferChunkBytes {
		return fiber.NewError(fiber.StatusRequestEntityTooLarge, "Upload chunks must contain between 1 byte and 256 KiB.")
	}
	offset, err := strconv.ParseInt(strings.TrimSpace(c.Get("X-File-Offset")), 10, 64)
	if err != nil || offset < 0 || offset > fileUploadMaxBytes || int64(len(body)) > fileUploadMaxBytes-offset {
		return validationError{"offset": {"A valid upload offset is required."}}
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	digest := strings.ToLower(strings.TrimSpace(c.Get("X-File-SHA256")))
	if digest != "" {
		sum := sha256.Sum256(body)
		if digest != hex.EncodeToString(sum[:]) {
			return validationError{"sha256": {"File chunk checksum mismatch."}}
		}
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "file_write_chunk", "payload": map[string]string{
		"transfer_id": transferID, "offset": strconv.FormatInt(offset, 10), "data_base64": base64.StdEncoding.EncodeToString(body), "sha256": digest,
	}}, 30*time.Second)
	if errors.Is(requestErr, agentbus.ErrTimeout) || errors.Is(requestErr, agentbus.ErrUnavailable) {
		return fiber.NewError(504, "File chunk acknowledgement timed out.")
	}
	if err := fileTransferReply(reply, requestErr, "File upload failed"); err != nil {
		return err
	}
	next := offset + int64(len(body))
	data, ok := reply.(map[string]any)
	ack, ackOK := wireInt64(data["offset"])
	if !ok || !ackOK || ack != next {
		return fiber.NewError(502, "Invalid response from the agent.")
	}
	if digest != "" && data["sha256"] != digest {
		return fiber.NewError(502, "Agent did not confirm the file chunk checksum.")
	}
	s.recordUploadChunk(transferID, id, offset, body)
	return c.JSON(fiber.Map{"offset": next, "sha256": data["sha256"]})
}

func (s *Server) finishAgentFileUpload(c fiber.Ctx) error {
	payload := map[string]string{}
	if len(c.Body()) > 0 {
		var input struct {
			SHA256 string `json:"sha256"`
		}
		if err := c.Bind().JSON(&input); err != nil {
			return validationError{"sha256": {"A valid SHA-256 digest is required."}}
		}
		input.SHA256 = strings.ToLower(strings.TrimSpace(input.SHA256))
		if input.SHA256 != "" {
			digest, err := hex.DecodeString(input.SHA256)
			if err != nil || len(digest) != 32 {
				return validationError{"sha256": {"A valid SHA-256 digest is required."}}
			}
			payload["sha256"] = input.SHA256
		}
	}
	return s.completeAgentFileUpload(c, "file_write_finish", payload)
}

func (s *Server) abortAgentFileUpload(c fiber.Ctx) error {
	return s.completeAgentFileUpload(c, "file_write_abort", nil)
}

func (s *Server) completeAgentFileUpload(c fiber.Ctx, command string, payload map[string]string) error {
	agent := s.fileAgent
	if command == "file_write_abort" {
		agent = s.commandAgent // discarding a staged upload stays possible
	}
	id, hostname, err := agent(c)
	if err != nil {
		return err
	}
	transferID, err := fileTransferID(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if scan := s.takeUploadScan(transferID, id); scan != nil && command == "file_write_finish" {
		if err := s.scanRemoteFile(c, principal(c).User.Username, id, hostname, scan.name, "upload", scan.data); err != nil {
			// The agent only commits on finish, so aborting discards the staged file.
			_, _ = s.NATS.Request(c.Context(), id, map[string]any{"func": "file_write_abort", "payload": map[string]string{"transfer_id": transferID}}, 30*time.Second)
			return err
		}
	}
	if payload == nil {
		payload = map[string]string{}
	}
	payload["transfer_id"] = transferID
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": command, "payload": payload}, 30*time.Second)
	if err := fileTransferReply(reply, requestErr, "File upload failed"); err != nil {
		return err
	}
	if command == "file_write_abort" {
		return c.SendStatus(fiber.StatusNoContent)
	}
	data, _ := reply.(map[string]any)
	return c.JSON(fiber.Map{"status": "ok", "sha256": data["sha256"]})
}

func fileTransferReply(reply any, err error, label string) error {
	if errors.Is(err, agentbus.ErrTimeout) || errors.Is(err, agentbus.ErrUnavailable) {
		return fiber.NewError(400, "Unable to contact the agent")
	}
	if err != nil {
		return fiber.NewError(502, "Invalid response from the agent.")
	}
	if text, ok := reply.(string); ok && text == "ok" {
		return nil
	}
	data, ok := reply.(map[string]any)
	if !ok {
		return fiber.NewError(502, "Invalid response from the agent.")
	}
	if failure, present := data["error"]; present {
		return fiber.NewError(400, label+": "+pyStr(failure))
	}
	if data["ok"] != true && data["status"] != "ok" && data["status"] != "ready" {
		return fiber.NewError(502, "Invalid response from the agent.")
	}
	return nil
}

func (s *Server) agentFileMkdir(c fiber.Ctx) error {
	var input struct {
		Directory string `json:"directory"`
		Name      string `json:"name"`
	}
	if err := c.Bind().JSON(&input); err != nil {
		return validationError{"detail": {"Invalid directory metadata."}}
	}
	input.Directory, input.Name = strings.TrimSpace(input.Directory), strings.TrimSpace(input.Name)
	if !validAgentFilePath(input.Directory) {
		return validationError{"directory": {"A valid directory is required."}}
	}
	if !validAgentFileName(input.Name) {
		return validationError{"name": {"A valid file name is required."}}
	}
	return s.mutateAgentFile(c, "file_mkdir", map[string]string{"directory": input.Directory, "name": input.Name}, "file_mkdir")
}

func (s *Server) agentFileRename(c fiber.Ctx) error {
	var input struct {
		Path    string `json:"path"`
		NewName string `json:"new_name"`
	}
	if err := c.Bind().JSON(&input); err != nil {
		return validationError{"detail": {"Invalid file metadata."}}
	}
	input.Path, input.NewName = strings.TrimSpace(input.Path), strings.TrimSpace(input.NewName)
	if !validAgentFilePath(input.Path) {
		return validationError{"path": {"A valid path is required."}}
	}
	if !validAgentFileName(input.NewName) {
		return validationError{"new_name": {"A valid file name is required."}}
	}
	return s.mutateAgentFile(c, "file_rename", map[string]string{"path": input.Path, "new_name": input.NewName}, "file_rename")
}

func (s *Server) agentFileDelete(c fiber.Ctx) error {
	var input struct {
		Path string `json:"path"`
	}
	if err := c.Bind().JSON(&input); err != nil {
		return validationError{"path": {"A valid path is required."}}
	}
	input.Path = strings.TrimSpace(input.Path)
	if !validAgentFilePath(input.Path) {
		return validationError{"path": {"A valid path is required."}}
	}
	return s.mutateAgentFile(c, "file_delete", map[string]string{"path": input.Path}, "file_delete")
}

// fileReplaceMaxBytes entspricht dem Editorlimit und dem Limit des Agents.
const fileReplaceMaxBytes = 512 << 10

// replaceAgentFileContent schreibt eine kleine Textdatei an Ort und Stelle neu, damit
// Besitzer, Rechte (auch Windows-ACLs) und harte Links erhalten bleiben. Der Agent legt
// vorher eine Sicherung an und lehnt Symlinks und Sonderdateien ab. Das Audit hält Pfad,
// Größe und Prüfsumme fest, nie den Inhalt.
func (s *Server) replaceAgentFileContent(c fiber.Ctx) error {
	path, _ := lastQuery(c, "path")
	path = strings.TrimSpace(path)
	if !validAgentFilePath(path) {
		return validationError{"path": {"A valid path is required."}}
	}
	body := c.Body()
	if len(body) > fileReplaceMaxBytes {
		return fiber.NewError(fiber.StatusRequestEntityTooLarge, "Edited files may not exceed 512 KiB.")
	}
	id, hostname, err := s.fileAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "file_replace_content", "payload": map[string]string{
		"path": path, "content_base64": base64.StdEncoding.EncodeToString(body)}}, 30*time.Second)
	if err := fileTransferReply(reply, requestErr, "File save failed"); err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	actor := principal(c).User.Username
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: actor, Agent: &hostname, AgentID: &id,
		Action: "file_replace_content", ObjectType: "agent", Message: actor + " performed file_replace_content on " + hostname + ".",
		AfterValue: map[string]any{"path": path, "size": len(body), "sha256": hex.EncodeToString(sum[:])}, DebugInfo: map[string]any{"ip": clientIP(c)}}); err != nil {
		return err
	}
	out := fiber.Map{"status": "ok", "backup_path": nil}
	if data, ok := reply.(map[string]any); ok {
		if backup, ok := data["backup_path"].(string); ok {
			out["backup_path"] = backup
		}
	}
	return c.JSON(out)
}

func (s *Server) mutateAgentFile(c fiber.Ctx, command string, payload map[string]string, action string) error {
	id, hostname, err := s.fileAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": command, "payload": payload}, 15*time.Second)
	if err := fileTransferReply(reply, requestErr, "File operation failed"); err != nil {
		return err
	}
	actor := principal(c).User.Username
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: actor, Agent: &hostname, AgentID: &id,
		Action: action, ObjectType: "agent", Message: actor + " performed " + action + " on " + hostname + ".",
		AfterValue: payload, DebugInfo: map[string]any{"ip": clientIP(c)}}); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"status": "ok"})
}

func fileBrowseResponse(reply any, err error, path string) (int, any) {
	if errors.Is(err, agentbus.ErrTimeout) || errors.Is(err, agentbus.ErrUnavailable) {
		return 400, "Unable to contact the agent"
	}
	if err != nil {
		return 502, fiber.Map{"detail": "Invalid response from the agent."}
	}
	if text, ok := reply.(string); ok && (text == "timeout" || text == "natsdown") {
		return 400, "Unable to contact the agent"
	}
	data, ok := reply.(map[string]any)
	if !ok {
		return 502, fiber.Map{"detail": "Invalid response from the agent."}
	}
	if failure, present := data["error"]; present {
		switch failure.(type) {
		case map[string]any, []any:
			return 502, fiber.Map{"detail": "Invalid response from the agent."}
		}
		return 400, "File browse failed: " + pyStr(failure)
	}
	entries, ok := data["entries"].([]any)
	if !ok {
		return 502, fiber.Map{"detail": "Invalid response from the agent."}
	}
	for _, entry := range entries {
		if _, ok := entry.(map[string]any); !ok {
			return 502, fiber.Map{"detail": "Invalid response from the agent."}
		}
	}
	out := fiber.Map{"path": path, "parent": "", "entries": entries}
	for _, key := range []string{"path", "parent"} {
		if value, present := data[key]; present {
			out[key] = value
		}
	}
	// Agents mit file_replace_content melden das in jeder Liste; der Editor speichert dann an Ort und Stelle.
	out["replace_content"] = data["replace_content"] == true
	if _, present := data["total"]; present {
		total, totalOK := wireInt64(data["total"])
		offset, offsetOK := wireInt64(data["offset"])
		next, nextOK := wireInt64(data["next_offset"])
		more, moreOK := data["has_more"].(bool)
		if !totalOK || !offsetOK || !nextOK || !moreOK || total < 0 || offset < 0 || next < offset || next > total || int64(len(entries)) > next-offset || more != (next < total) {
			return 502, fiber.Map{"detail": "Invalid pagination from the agent."}
		}
		out["total"], out["offset"], out["next_offset"], out["has_more"] = total, offset, next, more
	}
	return 200, out
}

func fileReadResponse(reply any, err error) (int, string, []byte, any) {
	if errors.Is(err, agentbus.ErrTimeout) || errors.Is(err, agentbus.ErrUnavailable) {
		return 400, "", nil, "Unable to contact the agent"
	}
	if err != nil {
		return 502, "", nil, fiber.Map{"detail": "Invalid response from the agent."}
	}
	data, ok := reply.(map[string]any)
	if !ok {
		return 502, "", nil, fiber.Map{"detail": "Invalid response from the agent."}
	}
	if failure, present := data["error"]; present {
		switch failure.(type) {
		case map[string]any, []any:
			return 502, "", nil, fiber.Map{"detail": "Invalid response from the agent."}
		}
		return 400, "", nil, "File download failed: " + pyStr(failure)
	}
	name := strings.TrimSpace(pyStr(data["name"]))
	encoded := strings.TrimSpace(pyStr(data["data_base64"]))
	if name == "" || name == "None" || encoded == "" || encoded == "None" {
		return 502, "", nil, fiber.Map{"detail": "Invalid response from the agent."}
	}
	content, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if decodeErr != nil {
		return 502, "", nil, fiber.Map{"detail": "Invalid response from the agent."}
	}
	return 200, name, content, nil
}

func pageLegacyFileBrowse(out fiber.Map, query string, offset, limit int) {
	if _, native := out["total"]; !native {
		// Older agents return a full listing; keep search and paging usable.
		entries := out["entries"].([]any)
		filtered := make([]any, 0, len(entries))
		for _, entry := range entries {
			if strings.Contains(strings.ToLower(pyStr(entry.(map[string]any)["name"])), strings.ToLower(query)) {
				filtered = append(filtered, entry)
			}
		}
		total := len(filtered)
		start, end := min(offset, total), total
		if limit > 0 {
			end = min(total, start+limit)
		}
		out["entries"], out["total"], out["offset"], out["next_offset"], out["has_more"] = filtered[start:end], total, start, end, end < total
	}
}

func fileUploadStartResponse(reply any, transferID string, size int64, resuming bool) (fiber.Map, error) {
	data, ok := reply.(map[string]any)
	if !ok || data["transfer_id"] != transferID {
		return nil, fiber.NewError(502, "Invalid response from the agent.")
	}
	out := fiber.Map{"transfer_id": transferID, "chunk_size": fileTransferChunkBytes, "supports_retry": data["supports_retry"] == true, "checksums": data["checksums"] == true, "supports_resume": data["supports_resume"] == true}
	if data["supports_resume"] == true {
		offset, valid := wireInt64(data["offset"])
		prefix, prefixOK := data["prefix_sha256"].(string)
		digest, err := hex.DecodeString(prefix)
		if !valid || offset < 0 || offset > size || (!resuming && offset != 0) || !prefixOK || err != nil || len(digest) != sha256.Size || data["checksums"] != true {
			return nil, fiber.NewError(502, "Invalid upload checkpoint from the agent.")
		}
		out["offset"], out["prefix_sha256"] = offset, strings.ToLower(prefix)
	} else if resuming {
		return nil, fiber.NewError(409, "This agent does not support upload resume.")
	}
	return out, nil
}
