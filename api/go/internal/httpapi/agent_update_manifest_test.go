package httpapi

import (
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
