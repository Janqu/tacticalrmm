package httpapi

// Report asset management: a port of ee/reporting/storage.py (a Django
// FileSystemStorage) and the asset views. Every filesystem path goes through
// eeAssetStore.path, which is Django's safe_join against the asset root.

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type eeSuspicious string

func (e eeSuspicious) Error() string { return string(e) }

type eeAssetStore struct{ location, baseURL string }

func (s *Server) eeAssets(c fiber.Ctx) eeAssetStore {
	location := os.Getenv("REPORTING_ASSETS_BASE_PATH")
	if location == "" {
		location = "/opt/tactical/reporting/assets"
	}
	if abs, err := filepath.Abs(location); err == nil {
		location = abs
	}
	// Django: settings.REPORTING_BASE_URL, default https://ALLOWED_HOSTS[0].
	base := os.Getenv("REPORTING_BASE_URL")
	if base == "" {
		base = "https://" + c.Hostname()
	}
	return eeAssetStore{location: location, baseURL: base + "/reporting/assets/"}
}

// path is FileSystemStorage.path(): django.utils._os.safe_join(location, name).
func (st eeAssetStore) path(name string) (string, error) {
	joined := name
	if !strings.HasPrefix(name, "/") {
		joined = st.location + "/" + name
	}
	final := filepath.Clean(joined)
	if final != st.location && !strings.HasPrefix(final, st.location+"/") && st.location != "/" {
		return "", eeSuspicious(fmt.Sprintf("The joined path (%s) is located outside of the base path component (%s)", final, st.location))
	}
	return final, nil
}

func (st eeAssetStore) exists(name string) (bool, error) {
	full, err := st.path(name)
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(full)
	return err == nil, nil
}

func (st eeAssetStore) isdir(name string) (bool, error) {
	full, err := st.path(name)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(full)
	return err == nil && info.IsDir(), nil
}

// url is FileSystemStorage.url(): urljoin(base_url, filepath_to_uri(name).lstrip("/")).
func (st eeAssetStore) url(name string) string {
	rel := strings.TrimLeft(eePyQuote(strings.ReplaceAll(name, `\`, "/"), "/~!*()'"), "/")
	base, err := url.Parse(st.baseURL)
	ref, refErr := url.Parse(rel)
	if err != nil || refErr != nil {
		return st.baseURL + rel
	}
	return base.ResolveReference(ref).String()
}

// eePyQuote is urllib.parse.quote.
func eePyQuote(text, safe string) string {
	var b strings.Builder
	for _, c := range []byte(text) {
		if ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') || strings.IndexByte("_.-~"+safe, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// ---- posixpath / pathlib equivalents ----

func eePySplit(p string) (string, string) {
	i := strings.LastIndex(p, "/") + 1
	head, tail := p[:i], p[i:]
	if trimmed := strings.TrimRight(head, "/"); trimmed != "" {
		head = trimmed
	}
	return head, tail
}

func eePyDirname(p string) string { d, _ := eePySplit(p); return d }

func eePyBasename(p string) string { return p[strings.LastIndex(p, "/")+1:] }

func eePyJoin(a, b string) string {
	if strings.HasPrefix(b, "/") {
		return b
	}
	if a == "" || strings.HasSuffix(a, "/") {
		return a + b
	}
	return a + "/" + b
}

func eePySplitext(p string) (string, string) {
	sep, dot := strings.LastIndex(p, "/"), strings.LastIndex(p, ".")
	if dot > sep {
		for i := sep + 1; i < dot; i++ {
			if p[i] != '.' {
				return p[:dot], p[dot:]
			}
		}
	}
	return p, ""
}

func eePyHasDotDot(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// ---- django.core.files storage logic ----

func eeValidateFileName(name string, allowRelative bool) error {
	base := eePyBasename(name)
	if base == "" || base == "." || base == ".." {
		return eeSuspicious(fmt.Sprintf("Could not derive file name from '%s'", name))
	}
	if allowRelative {
		p := strings.ReplaceAll(name, `\`, "/")
		if strings.HasPrefix(p, "/") || eePyHasDotDot(p) {
			return eeSuspicious(fmt.Sprintf("Detected path traversal attempt in '%s'", name))
		}
	} else if name != base {
		return eeSuspicious(fmt.Sprintf("File name '%s' includes path elements", name))
	}
	return nil
}

var eeInvalidFilename = regexp.MustCompile(`[^-\p{L}\p{N}_.]`)

// eeValidName is django.utils.text.get_valid_filename.
func eeValidName(name string) (string, error) {
	s := eeInvalidFilename.ReplaceAllString(strings.ReplaceAll(strings.TrimSpace(name), " ", "_"), "")
	if s == "" || s == "." || s == ".." {
		return "", eeSuspicious(fmt.Sprintf("Could not derive file name from '%s'", name))
	}
	return s, nil
}

const eeAlphaNumeric = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// availableName is Storage.get_available_name; maxLength 0 means None.
func (st eeAssetStore) availableName(name string, maxLength int) (string, error) {
	name = strings.ReplaceAll(name, `\`, "/")
	dir, file := eePySplit(name)
	if eePyHasDotDot(dir) {
		return "", eeSuspicious(fmt.Sprintf("Detected path traversal attempt in '%s'", dir))
	}
	if err := eeValidateFileName(file, false); err != nil {
		return "", err
	}
	root, ext := eePySplitext(file)
	for {
		exists, err := st.exists(name)
		if err != nil {
			return "", err
		}
		if !exists && !(maxLength > 0 && utf8.RuneCountInString(name) > maxLength) {
			return name, nil
		}
		name = eePyJoin(dir, root+"_"+eeRandom(7, eeAlphaNumeric)+ext)
		if maxLength == 0 {
			continue
		}
		if truncation := utf8.RuneCountInString(name) - maxLength; truncation > 0 {
			runes := []rune(root)
			root = ""
			if truncation < len(runes) {
				root = string(runes[:len(runes)-truncation])
			}
			if root == "" {
				return "", eeSuspicious(fmt.Sprintf(`Storage can not find an available filename for "%s". Please make sure that the corresponding file field allows sufficient "max_length".`, name))
			}
			name = eePyJoin(dir, root+"_"+eeRandom(7, eeAlphaNumeric)+ext)
		}
	}
}

// saveField is FieldFile.save() for ReportAsset.file (FileField, max_length=100).
func (st eeAssetStore) saveField(name string, content []byte) (string, error) {
	if err := eeValidateFileName(name, true); err != nil {
		return "", err
	}
	dir, file := eePySplit(strings.ReplaceAll(name, `\`, "/"))
	if eePyHasDotDot(dir) {
		return "", eeSuspicious(fmt.Sprintf("Detected path traversal attempt in '%s'", dir))
	}
	valid, err := eeValidName(file)
	if err != nil {
		return "", err
	}
	name = path.Clean(eePyJoin(dir, valid))
	if err := eeValidateFileName(name, true); err != nil {
		return "", err
	}
	if name, err = st.availableName(name, 100); err != nil {
		return "", err
	}
	if err := eeValidateFileName(name, true); err != nil {
		return "", err
	}
	if err := eeCheckAsset(name, content); err != nil {
		return "", err
	}
	return st.write(name, content)
}

// eeAssetTypes is the upload allowlist and the Content-Type eeAssetServe sends
// per extension. Assets are served without auth, so nothing a browser would
// run as a document (html, svg, xml, js) may be stored.
var eeAssetTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".ico": "image/x-icon",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".css": "text/css; charset=utf-8",
}

// eeCheckAsset rejects extensions outside eeAssetTypes and binary content
// whose magic bytes do not match the extension.
func eeCheckAsset(name string, content []byte) error {
	ext := strings.ToLower(path.Ext(name))
	if _, ok := eeAssetTypes[ext]; !ok {
		return eeSuspicious(fmt.Sprintf("File type '%s' is not allowed for report assets", ext))
	}
	has := func(prefix string) bool { return bytes.HasPrefix(content, []byte(prefix)) }
	var ok bool
	switch ext {
	case ".png":
		ok = has("\x89PNG\r\n\x1a\n")
	case ".jpg", ".jpeg":
		ok = has("\xff\xd8\xff")
	case ".gif":
		ok = has("GIF87a") || has("GIF89a")
	case ".webp":
		ok = len(content) >= 12 && has("RIFF") && string(content[8:12]) == "WEBP"
	case ".ico":
		ok = has("\x00\x00\x01\x00")
	case ".woff":
		ok = has("wOFF")
	case ".woff2":
		ok = has("wOF2")
	case ".ttf", ".otf":
		ok = has("\x00\x01\x00\x00") || has("OTTO") || has("true")
	case ".css":
		ok = true // served as text/css with nosniff
	}
	if !ok {
		return eeSuspicious(fmt.Sprintf("File content does not match its '%s' extension", ext))
	}
	return nil
}

// write is FileSystemStorage._save.
func (st eeAssetStore) write(name string, content []byte) (string, error) {
	full, err := st.path(name)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(full)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		if info, statErr := os.Stat(dir); statErr == nil && !info.IsDir() {
			return "", errors.New(dir + " exists and is not a directory.")
		}
		return "", err
	}
	for {
		f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if errors.Is(err, fs.ErrExist) {
			if name, err = st.availableName(name, 0); err != nil {
				return "", err
			}
			if full, err = st.path(name); err != nil {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(content)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return "", err
		}
		break
	}
	if err := os.Chmod(full, 0o644); err != nil { // FILE_UPLOAD_PERMISSIONS
		return "", err
	}
	var fileStat, rootStat syscall.Stat_t
	if syscall.Stat(full, &fileStat) == nil && syscall.Stat(st.location, &rootStat) == nil && fileStat.Gid != rootStat.Gid {
		_ = os.Chown(full, -1, int(rootStat.Gid))
	}
	rel, err := filepath.Rel(st.location, full)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

// eePyOSError formats an error like str() of the Python OSError Django raises.
func eePyOSError(err error) string {
	strerror := func(e error) (int, string) {
		var errno syscall.Errno
		if errors.As(e, &errno) {
			text := errno.Error()
			if text != "" {
				text = strings.ToUpper(text[:1]) + text[1:]
			}
			return int(errno), text
		}
		return 0, e.Error()
	}
	var link *os.LinkError
	if errors.As(err, &link) {
		n, text := strerror(link.Err)
		return fmt.Sprintf("[Errno %d] %s: %s -> %s", n, text, eePyRepr(link.Old), eePyRepr(link.New))
	}
	var p *fs.PathError
	if errors.As(err, &p) {
		n, text := strerror(p.Err)
		return fmt.Sprintf("[Errno %d] %s: %s", n, text, eePyRepr(p.Path))
	}
	return err.Error()
}

// eeFSError turns `except (OSError, SuspiciousFileOperation)` into notify_error.
func eeFSError(c fiber.Ctx, err error) error {
	var suspicious eeSuspicious
	var p *fs.PathError
	var link *os.LinkError
	if errors.As(err, &suspicious) || errors.As(err, &p) || errors.As(err, &link) || strings.HasSuffix(err.Error(), "exists and is not a directory.") {
		return c.Status(400).JSON(eePyOSError(err))
	}
	return err
}

// ---- views ----

func (s *Server) eeAssetRoutes(app *fiber.App, auth, optionalAuth fiber.Handler) {
	read := []string{fiber.MethodGet, fiber.MethodHead}
	perms := eeReportingPerms
	app.Add(read, "/reporting/assets/", auth, perms, s.eeAssetList)
	app.Add(read, "/reporting/assets/all/", auth, perms, s.eeAssetTree)
	app.Put("/reporting/assets/rename/", auth, perms, s.eeAssetRename)
	app.Post("/reporting/assets/newfolder/", auth, perms, s.eeAssetNewFolder)
	app.Post("/reporting/assets/delete/", auth, perms, s.eeAssetDelete)
	app.Post("/reporting/assets/upload/", auth, perms, s.eeAssetUpload)
	app.Add(read, "/reporting/assets/download/", auth, perms, s.eeAssetDownload)
	app.Add(read, "/reporting/queryschema/", auth, perms, eeQuerySchema)
	app.Add(read, "/reporting/assets/*", optionalAuth, s.eeAssetServe) // NginxRedirect, AllowAny
}

func (s *Server) eeAssetList(c fiber.Ctx) error {
	st := s.eeAssets(c)
	rel := strings.TrimLeft(c.Query("path"), "/")
	full, err := st.path(rel)
	if err != nil {
		return err // Django: uncaught SuspiciousFileOperation
	}
	entries, err := os.ReadDir(full)
	if errors.Is(err, fs.ErrNotExist) {
		return c.Status(400).JSON("The path is invalid")
	}
	if err != nil {
		return err
	}
	folders, files := []map[string]any{}, []map[string]any{}
	for _, entry := range entries {
		child := eePyJoin(rel, entry.Name())
		info, err := os.Stat(filepath.Join(full, entry.Name()))
		if err == nil && info.IsDir() {
			folders = append(folders, map[string]any{"name": entry.Name(), "path": child, "type": "folder", "size": nil, "url": st.url(child)})
			continue
		}
		if errors.Is(err, fs.ErrNotExist) {
			return c.Status(400).JSON("The path is invalid") // getsize() of a dangling link
		}
		if err != nil {
			return err
		}
		files = append(files, map[string]any{"name": entry.Name(), "path": child, "type": "file", "size": fmt.Sprint(info.Size()), "url": st.url(child)})
	}
	return c.JSON(append(folders, files...))
}

func (s *Server) eeAssetTree(c fiber.Ctx) error {
	st := s.eeAssets(c)
	var rows []struct {
		ID   string
		File string
	}
	if err := s.DB.WithContext(c.Context()).Raw("SELECT id::text AS id, file FROM reporting_reportasset").Scan(&rows).Error; err != nil {
		return err
	}
	ids := map[string]string{}
	for _, row := range rows {
		ids[row.File] = row.ID
	}
	onlyFolders := c.Query("onlyFolders") == "true"
	visited := map[[2]uint64]bool{}
	var walk func(dir string) (any, error)
	// Mirrors the view's os.walk() loop that returns on its first iteration:
	// an unreadable directory becomes null.
	walk = func(dir string) (any, error) {
		var stat syscall.Stat_t
		if syscall.Stat(dir, &stat) == nil {
			key := [2]uint64{uint64(stat.Dev), uint64(stat.Ino)}
			if visited[key] {
				return nil, errors.New("report asset directory cycle") // Python: RecursionError
			}
			visited[key] = true
			defer delete(visited, key)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, nil
		}
		rel, err := filepath.Rel(st.location, dir)
		if err != nil {
			return nil, err
		}
		node := map[string]any{"type": "folder", "name": filepath.Base(dir), "path": rel, "children": []any{},
			"selectable": false, "icon": "folder", "iconColor": "yellow-9"}
		if rel == "." {
			node["name"], node["path"] = "Report Assets", ""
		}
		children := []any{}
		var files []string
		for _, entry := range entries {
			if info, err := os.Stat(filepath.Join(dir, entry.Name())); err == nil && info.IsDir() {
				child, err := walk(filepath.Join(dir, entry.Name()))
				if err != nil {
					return nil, err
				}
				children = append(children, child)
			} else {
				files = append(files, entry.Name())
			}
		}
		if !onlyFolders {
			for _, name := range files {
				fileRel := name
				if rel != "." {
					fileRel = rel + "/" + name
				}
				if id, ok := ids[fileRel]; ok {
					children = append(children, map[string]any{"id": id, "type": "file", "name": name, "path": fileRel, "icon": "description"})
				}
			}
		}
		node["children"] = children
		return node, nil
	}
	root, err := walk(st.location)
	if err != nil {
		return err
	}
	return c.JSON([]any{root})
}

func (s *Server) eeAssetRename(c fiber.Ctx) error {
	st := s.eeAssets(c)
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	problems := nestedValidation{}
	var oldPath, newName string
	if raw, ok := input["path"]; !ok {
		problems["path"] = []string{"This field is required."}
	} else if value, messages := charField(raw, unlimited, false, false); len(messages) > 0 {
		problems["path"] = messages
	} else if exists, err := st.exists(*value); err != nil {
		return c.Status(400).JSON(err.Error()) // Django: SuspiciousOperation, 400
	} else if !exists {
		problems["path"] = []string{"Path does not exist on the file system"}
	} else {
		oldPath = *value
	}
	if raw, ok := input["newName"]; !ok {
		problems["newName"] = []string{"This field is required."}
	} else if value, messages := charField(raw, unlimited, false, false); len(messages) > 0 {
		problems["newName"] = messages
	} else {
		newName = *value
	}
	if len(problems) > 0 {
		return c.Status(400).JSON(problems)
	}
	oldPath = strings.TrimLeft(oldPath, "/")
	parent := ""
	if exists, err := st.exists(oldPath); err != nil {
		return eeFSError(c, err)
	} else if exists {
		parent = eePyDirname(oldPath)
	}
	name, err := st.availableName(eePyJoin(parent, newName), 0)
	if err != nil {
		return eeFSError(c, err)
	}
	from, err := st.path(oldPath)
	if err != nil {
		return eeFSError(c, err)
	}
	to, err := st.path(name)
	if err != nil {
		return eeFSError(c, err)
	}
	if info, err := os.Stat(from); err == nil && info.Mode().IsRegular() {
		content, err := os.ReadFile(from)
		if err != nil {
			return eeFSError(c, err)
		}
		if err := eeCheckAsset(name, content); err != nil {
			return eeFSError(c, err)
		}
	}
	if err := os.Rename(from, to); err != nil {
		return eeFSError(c, err)
	}
	// Django updates the asset row only for files; a renamed folder keeps
	// its children's stored paths.
	if info, err := os.Stat(to); err == nil && info.Mode().IsRegular() {
		result := s.DB.WithContext(c.Context()).Exec("UPDATE reporting_reportasset SET file = ? WHERE file = ?", name, oldPath)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errors.New("ReportAsset.DoesNotExist") // Django: uncaught, 500
		}
	}
	return c.JSON(name)
}

func (s *Server) eeAssetNewFolder(c fiber.Ctx) error {
	st := s.eeAssets(c)
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	rel := ""
	if raw, ok := input["path"]; ok {
		if json.Unmarshal(raw, &rel) != nil {
			return errors.New("path is not a string") // Django: AttributeError, 500
		}
		rel = strings.TrimLeft(rel, "/")
	}
	if rel == "" {
		return c.Status(400).JSON("'path' in required.")
	}
	name, err := st.availableName(rel, 0)
	if err != nil {
		return eeFSError(c, err)
	}
	if err := os.Mkdir(filepath.Join(st.location, name), 0o777); err != nil {
		return eeFSError(c, err)
	}
	return c.JSON(name)
}

func (s *Server) eeAssetDelete(c fiber.Ctx) error {
	st := s.eeAssets(c)
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	raw, ok := input["paths"]
	var items []json.RawMessage
	switch {
	case !ok:
		return c.Status(400).JSON(map[string][]string{"paths": {"This field is required."}})
	case jsonType(raw) == "NoneType":
		return c.Status(400).JSON(map[string][]string{"paths": {"This field may not be null."}})
	case jsonType(raw) != "list" || json.Unmarshal(raw, &items) != nil:
		return c.Status(400).JSON(map[string][]string{"paths": {fmt.Sprintf("Expected a list of items but got type \"%s\".", jsonType(raw))}})
	}
	tx := func() *gorm.DB { return s.DB.WithContext(c.Context()) }
	for _, item := range items {
		rel := ""
		if eePyTruthy(item) {
			if json.Unmarshal(item, &rel) != nil {
				return errors.New("path is not a string") // Django: AttributeError, 500
			}
			rel = strings.TrimLeft(rel, "/")
		}
		full, err := st.path(rel)
		if err != nil {
			return eeFSError(c, err)
		}
		if info, err := os.Stat(full); err == nil && info.IsDir() {
			// Deliberate deviation: Django would rmtree the whole asset root.
			if full == st.location {
				return c.Status(400).JSON("The report assets root folder cannot be deleted")
			}
			if info, err := os.Lstat(full); err == nil && info.Mode()&os.ModeSymlink != 0 {
				return c.Status(400).JSON("Cannot call rmtree on a symbolic link")
			}
			if err := os.RemoveAll(full); err != nil {
				return eeFSError(c, err)
			}
			if err := tx().Exec("DELETE FROM reporting_reportasset WHERE left(file, ?) = ?", utf8.RuneCountInString(rel)+1, rel+"/").Error; err != nil {
				return err
			}
			continue
		}
		var names []string
		if err := tx().Raw("SELECT file FROM reporting_reportasset WHERE file = ?", rel).Scan(&names).Error; err != nil {
			return err
		}
		target := full
		if len(names) == 1 {
			if target, err = st.path(names[0]); err != nil {
				return eeFSError(c, err)
			}
		}
		// FileSystemStorage.delete(): rmdir for directories, ignore missing files.
		if info, err := os.Stat(target); err == nil && info.IsDir() {
			err = syscall.Rmdir(target)
			if err != nil {
				return eeFSError(c, &fs.PathError{Op: "rmdir", Path: target, Err: err})
			}
		} else if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return eeFSError(c, err)
		}
		if len(names) == 1 {
			if err := tx().Exec("DELETE FROM reporting_reportasset WHERE file = ?", rel).Error; err != nil {
				return err
			}
		}
	}
	return drfEmpty(c)
}

// eeMultipart keeps request.FILES' key order (first occurrence, last value).
func eeMultipart(c fiber.Ctx) (fields map[string]string, keys []string, files map[string][]byte, err error) {
	fields, files = map[string]string{}, map[string][]byte{}
	mediaType, params, parseErr := mime.ParseMediaType(c.Get("Content-Type"))
	if parseErr != nil || mediaType != "multipart/form-data" {
		input, err := jsonObject(c)
		if err != nil {
			return nil, nil, nil, err
		}
		if raw, ok := input["parentPath"]; ok {
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return nil, nil, nil, errors.New("parentPath is not a string")
			}
			fields["parentPath"] = value
		}
		return fields, nil, files, nil
	}
	reader := multipart.NewReader(bytes.NewReader(c.Body()), params["boundary"])
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return fields, keys, files, nil
		}
		if err != nil {
			return nil, nil, nil, fiber.NewError(400, "Multipart form parse error - "+err.Error())
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, nil, nil, fiber.NewError(400, "Multipart form parse error - "+err.Error())
		}
		key := part.FormName()
		if part.FileName() == "" {
			fields[key] = string(data)
			continue
		}
		if _, seen := files[key]; !seen {
			keys = append(keys, key)
		}
		files[key] = data
	}
}

func (s *Server) eeAssetUpload(c fiber.Ctx) error {
	st := s.eeAssets(c)
	fields, keys, files, err := eeMultipart(c)
	if err != nil {
		return err
	}
	rel := strings.TrimLeft(fields["parentPath"], "/")
	isDir, err := st.isdir(rel)
	if err != nil {
		return eeFSError(c, err)
	}
	if !isDir {
		return c.Status(400).JSON("parentPath doesn't point to a directory")
	}
	out := map[string]any{}
	for _, key := range keys {
		name, err := st.saveField(eePyJoin(rel, key), files[key])
		if err != nil {
			return eeFSError(c, err)
		}
		var id string
		if err := s.DB.WithContext(c.Context()).Raw("INSERT INTO reporting_reportasset (id, file) VALUES (gen_random_uuid(), ?) RETURNING id::text", name).Scan(&id).Error; err != nil {
			return err
		}
		out[key] = map[string]any{"id": id, "filename": name}
	}
	return c.JSON(out)
}

var eeEncodingTypes = map[string]string{".gz": "application/gzip", ".bz2": "application/x-bzip", ".xz": "application/x-xz", ".br": "application/x-brotli", ".Z": "application/x-compress"}

// eeAttachment sets Django FileResponse(as_attachment=True) headers.
func eeAttachment(c fiber.Ctx, filename string, size int64) {
	ext := filepath.Ext(filename)
	contentType := eeEncodingTypes[ext]
	if contentType == "" {
		contentType = eeEncodingTypes[strings.ToLower(ext)]
		if ext == ".z" {
			contentType = ""
		}
	}
	if contentType == "" {
		if guessed := mime.TypeByExtension(ext); guessed != "" {
			contentType, _, _ = strings.Cut(guessed, ";")
		} else {
			contentType = "application/octet-stream"
		}
	}
	c.Set("Content-Type", contentType)
	disposition := `attachment; filename="` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(filename) + `"`
	for _, r := range filename {
		if r > 127 {
			disposition = "attachment; filename*=utf-8''" + eePyQuote(filename, "/")
			break
		}
	}
	c.Set("Content-Disposition", disposition)
	c.Set("Content-Length", fmt.Sprint(size))
}

func (s *Server) eeAssetDownload(c fiber.Ctx) error {
	st := s.eeAssets(c)
	full, err := st.path(strings.TrimLeft(c.Query("path"), "/"))
	if err != nil {
		return eeFSError(c, err)
	}
	if info, err := os.Stat(full); err == nil && info.IsDir() {
		archive, err := eeZipDirectory(full)
		if err != nil {
			return eeFSError(c, err)
		}
		size, _ := archive.Seek(0, io.SeekEnd)
		if _, err := archive.Seek(0, io.SeekStart); err != nil {
			archive.Close()
			return err
		}
		// shutil.make_archive(base_name=full + ".zip") appends another ".zip".
		eeAttachment(c, filepath.Base(full)+".zip.zip", size)
		return c.SendStream(archive, int(size))
	}
	f, err := os.Open(full)
	if err != nil {
		return eeFSError(c, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	eeAttachment(c, filepath.Base(full), info.Size())
	return c.SendStream(f, int(info.Size()))
}

// eeZipDirectory writes shutil.make_archive's entries to an unlinked temp file.
func eeZipDirectory(root string) (*os.File, error) {
	archive, err := os.CreateTemp("", "qdt-report-assets-*.zip")
	if err != nil {
		return nil, err
	}
	os.Remove(archive.Name())
	writer := zip.NewWriter(archive)
	err = filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil // os.walk ignores unreadable directories
		}
		rel, _ := filepath.Rel(root, p)
		info, statErr := os.Stat(p)
		if statErr != nil {
			return nil
		}
		if info.IsDir() {
			header := &zip.FileHeader{Name: filepath.ToSlash(rel) + "/", Modified: info.ModTime()}
			header.SetMode(info.Mode())
			_, err := writer.CreateHeader(header)
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		header, _ := zip.FileInfoHeader(info)
		header.Name, header.Method = filepath.ToSlash(rel), zip.Deflate
		w, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	})
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		archive.Close()
		return nil, err
	}
	return archive, nil
}

// eeAssetServe is NginxRedirect: nginx serves /assets/ as an internal location.
func (s *Server) eeAssetServe(c fiber.Ctx) error {
	hex, ok := eePyUUIDHex(c.Query("id"))
	if !ok {
		return c.Status(400).JSON("There was a error processing the request")
	}
	// uuid.UUID(id, version=4) forces the version and variant bits.
	b := []byte(hex)
	b[12] = '4'
	variant := strings.IndexByte("0123456789abcdef", b[16])
	b[16] = "0123456789abcdef"[(variant&0x3)|0x8]
	id := eeFormatUUID(string(b))
	var names []string
	if err := s.DB.WithContext(c.Context()).Raw("SELECT file FROM reporting_reportasset WHERE id = ?", id).Scan(&names).Error; err != nil {
		return err
	}
	if len(names) == 0 {
		return lookupError(gorm.ErrRecordNotFound, "ReportAsset")
	}
	requested, err := url.PathUnescape(c.Params("*"))
	if err != nil {
		requested = c.Params("*")
	}
	requested, _, _ = strings.Cut(requested, "?")
	if names[0] != requested {
		return fiber.NewError(403, forbiddenMessage)
	}
	c.Set("X-Accel-Redirect", "/assets/"+requested)
	// Never text/html: assets are public. Files stored before the upload
	// allowlist fall back to an octet-stream download.
	contentType, known := eeAssetTypes[strings.ToLower(path.Ext(requested))]
	if !known {
		contentType = "application/octet-stream"
	}
	c.Set("Content-Type", contentType)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if !strings.HasPrefix(contentType, "image/") && !strings.HasPrefix(contentType, "font/") {
		c.Set("Content-Disposition", "attachment")
	}
	return c.Status(200).Send(nil)
}

func eeQuerySchema(c fiber.Ctx) error {
	file := os.Getenv("REPORTING_QUERY_SCHEMA_FILE")
	if file == "" {
		file = "/rmm/api/tacticalrmm/static/reporting/schemas/query_schema.json"
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return c.Status(400).JSON("There was an error getting the file")
	}
	if err != nil {
		return err
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(data, &object) != nil {
		return errors.New("query schema is not a JSON object") // Django: JsonResponse TypeError/JSONDecodeError, 500
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return err
	}
	return c.Type("json").Send(compact.Bytes())
}
