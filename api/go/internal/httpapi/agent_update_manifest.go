package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

var agentArtifactFilePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Ed25519 update signatures share the checksum map under a key no artifact
// name can match (":" is not allowed in file names). Agents with an embedded
// public key verify them; the server only passes them through.
const agentSignatureKeyPrefix = "signature:"

func agentUpdateSignature(hashes map[string]string, name string) string {
	return hashes[agentSignatureKeyPrefix+name]
}

// Installers use the agent executable; Windows updates use the separate Inno package.
func publishedAgentArtifact(hashes map[string]string, version, platform, arch string, install bool) (string, error) {
	if _, ok := agentUpdateVersion(version); !ok {
		return "", errors.New("invalid release version")
	}
	name, err := qdtAgentArtifactName(version, platform, arch)
	if err != nil {
		return "", err
	}
	if install && platform == "windows" {
		name = "qdt-rmm-agent-" + version + "-windows-" + arch + ".exe"
	}
	if hashes[name] == "" {
		return "", errors.New("artifact not published for this platform and architecture")
	}
	return name, nil
}

func checkAgentArtifact(ctx context.Context, artifact string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, artifact, nil)
	if err != nil {
		return err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("artifact unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength == 0 {
		return errors.New("artifact unavailable")
	}
	return nil
}

func loadAgentUpdateManifest(ctx context.Context, base, version string) (map[string]string, error) {
	base, err := installerURL(base)
	if err != nil || !strings.HasPrefix(base, "https://") {
		return nil, errors.New("invalid artifact origin")
	}
	if _, valid := agentUpdateVersion(version); !valid || !strings.HasSuffix(base, "/"+version) {
		return nil, errors.New("artifact origin must pin the published version")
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
			File      string `json:"file"`
			SHA256    string `json:"sha256"`
			Signature string `json:"signature"`
		} `json:"artifacts"`
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Version != version || len(manifest.Artifacts) == 0 || len(manifest.Artifacts) > 1000 {
		return nil, errors.New("invalid artifact manifest")
	}
	hashes := map[string]string{}
	for _, a := range manifest.Artifacts {
		sum, err := hex.DecodeString(a.SHA256)
		if err != nil || len(sum) != 32 || !agentArtifactFilePattern.MatchString(a.File) || a.File == "." || a.File == ".." || path.Base(a.File) != a.File || strings.Contains(a.File, "\\") || hashes[a.File] != "" {
			return nil, errors.New("invalid artifact checksum entry")
		}
		hashes[a.File] = strings.ToLower(a.SHA256)
		if a.Signature != "" {
			if sig, err := base64.StdEncoding.DecodeString(a.Signature); err != nil || len(sig) != 64 {
				return nil, errors.New("invalid artifact signature entry")
			}
			hashes[agentSignatureKeyPrefix+a.File] = a.Signature
		}
	}
	return hashes, nil
}
