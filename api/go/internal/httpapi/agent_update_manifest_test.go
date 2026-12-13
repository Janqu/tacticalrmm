package httpapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentUpdateManifest(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	valid := `{"version":"2.11.1-qdt6","artifacts":[{"file":"qdt-rmm-agent-linux-amd64","sha256":"` + hash + `"}]}`
	sums, err := readAgentUpdateManifest(strings.NewReader(valid), "2.11.1-qdt6")
	if err != nil || sums["qdt-rmm-agent-linux-amd64"] != hash {
		t.Fatalf("valid manifest: %v %v", sums, err)
	}
	for _, bad := range []string{strings.Replace(valid, "qdt6", "qdt5", 1), strings.Replace(valid, hash, "bad", 1), strings.Replace(valid, "qdt-rmm-agent-linux-amd64", "../agent", 1), valid + "{}", strings.Repeat(" ", (1<<20)+1), strings.Replace(valid, "]}", `,{"file":"qdt-rmm-agent-linux-amd64","sha256":"`+hash+`"}]}`, 1)} {
		if _, err := readAgentUpdateManifest(strings.NewReader(bad), "2.11.1-qdt6"); err == nil {
			t.Fatal("invalid or ambiguous manifest accepted")
		}
	}
}

func TestPublishedAgentArtifact(t *testing.T) {
	hashes := map[string]string{
		"qdt-rmm-agent-2.11.1-qdt10-windows-amd64.exe":  strings.Repeat("ab", 32),
		"tacticalagent-v2.11.1-qdt10-windows-amd64.exe": strings.Repeat("cd", 32),
	}
	for _, install := range []bool{true, false} {
		name, err := publishedAgentArtifact(hashes, "2.11.1-qdt10", "windows", "amd64", install)
		if err != nil || hashes[name] == "" || strings.HasPrefix(name, "qdt-") != install {
			t.Fatalf("artifact purpose: %s %v", name, err)
		}
		if _, err := publishedAgentArtifact(hashes, "2.11.1-qdt10", "windows", "386", install); err == nil {
			t.Fatal("missing 32-bit artifact accepted")
		}
	}
	if _, err := publishedAgentArtifact(hashes, "../bad", "windows", "amd64", true); err == nil {
		t.Fatal("unsafe version accepted")
	}
}

func TestPublishedAgentArtifactFreeBSD(t *testing.T) {
	hashes := map[string]string{"qdt-rmm-agent-freebsd-amd64": strings.Repeat("ab", 32), "qdt-rmm-agent-freebsd-arm64": strings.Repeat("cd", 32)}
	for _, arch := range []string{"amd64", "arm64"} {
		for _, install := range []bool{true, false} {
			if name, err := publishedAgentArtifact(hashes, "2.11.1-qdt30", "freebsd", arch, install); err != nil || name != "qdt-rmm-agent-freebsd-"+arch {
				t.Fatalf("freebsd/%s install=%v: %q %v", arch, install, name, err)
			}
		}
	}
	if _, err := qdtAgentArtifactName("2.11.1-qdt30", "freebsd", "386"); err == nil {
		t.Fatal("freebsd/386 accepted")
	}
}

func TestArtifactPreflight(t *testing.T) {
	for _, code := range []int{200, 302, 404, 503} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodHead {
				t.Error("expected HEAD")
			}
			w.Header().Set("Content-Length", "128")
			w.WriteHeader(code)
		}))
		err := checkAgentArtifact(context.Background(), server.URL)
		server.Close()
		if (err == nil) != (code == 200) {
			t.Fatalf("status %d: %v", code, err)
		}
	}
}

func TestManifestRejectsShellAndURLCharacters(t *testing.T) {
	for _, name := range []string{"agent'bad.exe", "agent?x.exe", "agent#x.exe", "agent%20x.exe", "agent\n.exe"} {
		data := `{"version":"2.11.1-qdt10","artifacts":[{"file":"` + name + `","sha256":"` + strings.Repeat("ab", 32) + `"}]}`
		if _, err := readAgentUpdateManifest(strings.NewReader(data), "2.11.1-qdt10"); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
}

func TestManifestRequiresPinnedReleaseURL(t *testing.T) {
	for _, base := range []string{"http://example.invalid/2.11.1-qdt10", "https://example.invalid/latest", "https://example.invalid/2.11.1-qdt9"} {
		if _, err := loadAgentUpdateManifest(context.Background(), base, "2.11.1-qdt10"); err == nil {
			t.Fatalf("unpinned origin accepted: %s", base)
		}
	}
}

func TestAgentUpdateManifestSignaturePassThrough(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	sig := base64.StdEncoding.EncodeToString(make([]byte, 64))
	entry := func(file, signature string) string {
		return `{"file":"` + file + `","sha256":"` + hash + `","signature":"` + signature + `"}`
	}
	data := `{"version":"2.11.1-qdt11","artifacts":[` + entry("tacticalagent-v2.11.1-qdt11-windows-amd64.exe", sig) + `,` + entry("qdt-rmm-agent-linux-amd64", "") + `]}`
	hashes, err := readAgentUpdateManifest(strings.NewReader(data), "2.11.1-qdt11")
	if err != nil {
		t.Fatal(err)
	}
	signed, err := rolloutPackage(hashes, "2.11.1-qdt11", "https://rmm.example/2.11.1-qdt11", "windows", "amd64")
	if err != nil || signed["signature"] != sig || signed["sha256"] != hash {
		t.Fatalf("signed package: %v %v", signed, err)
	}
	// Unsigned releases keep working during the transition: the field stays empty.
	unsigned, err := rolloutPackage(hashes, "2.11.1-qdt11", "https://rmm.example/2.11.1-qdt11", "linux", "amd64")
	if err != nil || unsigned["signature"] != "" {
		t.Fatalf("unsigned package: %v %v", unsigned, err)
	}
	for _, bad := range []string{"not base64!", base64.StdEncoding.EncodeToString(make([]byte, 63))} {
		data := `{"version":"2.11.1-qdt11","artifacts":[` + entry("qdt-rmm-agent-linux-amd64", bad) + `]}`
		if _, err := readAgentUpdateManifest(strings.NewReader(data), "2.11.1-qdt11"); err == nil {
			t.Fatalf("malformed signature accepted: %q", bad)
		}
	}
}
