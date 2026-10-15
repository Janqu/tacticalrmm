package httpapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
)

func loadAgentUpdateManifest(ctx context.Context, base, version string) (map[string]string, error) {
	base, err := installerURL(base)
	if err != nil || !strings.HasPrefix(base, "https://") {
		return nil, errors.New("invalid artifact origin")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/manifest.json", nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("artifact manifest unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("artifact manifest unavailable")
	}
	return readAgentUpdateManifest(res.Body, version)
}

func readAgentUpdateManifest(reader io.Reader, version string) (map[string]string, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 1<<20 {
		return nil, errors.New("artifact manifest too large")
	}
	var manifest struct {
		Version   string `json:"version"`
		Artifacts []struct {
			File   string `json:"file"`
			SHA256 string `json:"sha256"`
		} `json:"artifacts"`
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Version != version || len(manifest.Artifacts) == 0 || len(manifest.Artifacts) > 1000 {
		return nil, errors.New("invalid artifact manifest")
	}
	hashes := map[string]string{}
	for _, a := range manifest.Artifacts {
		sum, err := hex.DecodeString(a.SHA256)
		if err != nil || len(sum) != 32 || a.File == "" || a.File == "." || a.File == ".." || path.Base(a.File) != a.File || strings.Contains(a.File, "\\") || hashes[a.File] != "" {
			return nil, errors.New("invalid artifact checksum entry")
		}
		hashes[a.File] = strings.ToLower(a.SHA256)
	}
	return hashes, nil
}
