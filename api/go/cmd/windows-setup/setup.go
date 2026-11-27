package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Set only at build time; a filename can never select an enrollment server.
var setupAPI = "https://api.q-dt.de"
var filenamePattern = regexp.MustCompile(`(?i)^QDT-Setup_([a-f0-9]{48})(?: \([0-9]+\))?\.exe$`)

type setupConfig struct {
	API    string `json:"api"`
	Token  string `json:"token"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

func setupID(filename string) (string, error) {
	match := filenamePattern.FindStringSubmatch(filepath.Base(filename))
	if match == nil {
		return "", errors.New("Die Setup-ID fehlt im Dateinamen. Bitte die EXE im RMM erneut herunterladen und ihren Dateinamen beibehalten.")
	}
	return strings.ToLower(match[1]), nil
}

func setupClient() *http.Client {
	return &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func resolveSetup(ctx context.Context, client *http.Client, api, id string) (setupConfig, error) {
	var cfg setupConfig
	raw, _ := json.Marshal(map[string]string{"id": id})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/api/v3/setup/resolve/", bytes.NewReader(raw))
	if err != nil {
		return cfg, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return cfg, errors.New("Der RMM-Server ist nicht erreichbar. Internetverbindung prüfen und Setup erneut starten.")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return cfg, errors.New("Der RMM-Server hat zu viele Setup-Anfragen erhalten. Bitte kurz warten und dieselbe EXE erneut starten.")
	}
	if resp.StatusCode >= 500 && resp.StatusCode <= 599 {
		return cfg, errors.New("Der RMM-Server kann das Setup gerade nicht vorbereiten. Bitte später dieselbe EXE erneut starten.")
	}
	if resp.StatusCode != 200 {
		return cfg, fmt.Errorf("Setup-Freigabe nicht verfügbar (HTTP %d). Bei abgelaufener oder verbrauchter Freigabe eine neue EXE herunterladen.", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&cfg); err != nil {
		return cfg, errors.New("Ungültige Setup-Antwort.")
	}
	u, err := url.Parse(cfg.URL)
	hash, hashErr := hex.DecodeString(cfg.SHA256)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || cfg.API != api || hashErr != nil || len(hash) != 32 || !strings.HasPrefix(cfg.Token, "qdti1.") || len(cfg.Token) > 1024 || strings.ContainsAny(cfg.Token, "\r\n\x00") {
		return cfg, errors.New("Ungültige Installationsdaten vom RMM-Server.")
	}
	return cfg, nil
}

func refreshSetupToken(ctx context.Context, client *http.Client, cfg setupConfig, id string) (setupConfig, error) {
	fresh, err := resolveSetup(ctx, client, cfg.API, id)
	if err != nil {
		return cfg, err
	}
	if !strings.EqualFold(fresh.SHA256, cfg.SHA256) {
		return cfg, errors.New("Der veröffentlichte Agent wurde während des Setups geändert. Bitte dieselbe EXE erneut starten.")
	}
	cfg.Token = fresh.Token
	return cfg, nil
}

func downloadAgent(ctx context.Context, client *http.Client, cfg setupConfig, path string) error {
	for attempt := 0; ; attempt++ {
		retry, err := downloadAgentAttempt(ctx, client, cfg, path)
		if !retry || attempt == 2 || ctx.Err() != nil {
			return err
		}
		fmt.Printf("Download vorübergehend fehlgeschlagen. Neuer Versuch (%d/3) …\n", attempt+2)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * time.Second):
		}
	}
}

func downloadAgentAttempt(ctx context.Context, client *http.Client, cfg setupConfig, path string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL, nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return true, errors.New("Agent-Download fehlgeschlagen. Bitte Internetverbindung prüfen.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		retry := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 && resp.StatusCode <= 599
		return retry, fmt.Errorf("Agent-Download fehlgeschlagen (HTTP %d).", resp.StatusCode)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	hash := sha256.New()
	progress := &downloadProgress{output: os.Stdout}
	n, copyErr := io.Copy(io.MultiWriter(file, hash, progress), io.LimitReader(resp.Body, (64<<20)+1))
	closeErr := file.Close()
	if closeErr != nil {
		return false, closeErr
	}
	if copyErr != nil {
		// Remove only the file created by this attempt before retrying a broken transfer.
		if err := os.Remove(path); err != nil {
			return false, err
		}
		var fileErr *os.PathError
		return !errors.As(copyErr, &fileErr), errors.New("Agent-Download wurde unterbrochen.")
	}
	if n > 64<<20 {
		return false, errors.New("Der Agent-Download überschreitet die zulässige Größe von 64 MiB. Bitte die Veröffentlichung im RMM prüfen.")
	}
	if hex.EncodeToString(hash.Sum(nil)) != strings.ToLower(cfg.SHA256) {
		return false, errors.New("Prüfsumme des Agenten stimmt nicht. Installation abgebrochen.")
	}
	fmt.Printf("Download vollständig geprüft (%.1f MiB).\n", float64(n)/(1<<20))
	return false, nil
}

type downloadProgress struct {
	output io.Writer
	bytes  int64
}

func (p *downloadProgress) Write(data []byte) (int, error) {
	before := p.bytes / (4 << 20)
	p.bytes += int64(len(data))
	if p.bytes/(4<<20) > before {
		fmt.Fprintf(p.output, "Heruntergeladen: %.1f MiB …\n", float64(p.bytes)/(1<<20))
	}
	return len(data), nil
}
