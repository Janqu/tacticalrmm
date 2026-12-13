package agentbus

import (
	"encoding/json"
	"golang.org/x/crypto/bcrypt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProvisionerRandomTokenHashCost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	token := "237efac3d11de9bd406c5e509531afb5a013d172"
	p, err := NewProvisioner(path, "service", token)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.write([]brokerCredential{{AgentID: "agent-random", Token: token}, {AgentID: "agent-short", Token: "password"}}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Authorization struct {
			Users []brokerUser `json:"users"`
		} `json:"authorization"`
	}
	if err = json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	service, err := NewProvisioner(filepath.Join(t.TempDir(), "service.json"), "service", strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	if err = service.write(nil); err != nil {
		t.Fatal(err)
	}
	cost, err := bcrypt.Cost([]byte(service.hashes["service"].hash))
	if err != nil || cost != bcrypt.MinCost {
		t.Fatal("random 256-bit service secret uses wrong hash cost")
	}
	for _, u := range config.Authorization.Users {
		expected := bcrypt.DefaultCost
		password := token
		if u.User == "agent-random" {
			expected = bcrypt.MinCost
		}
		if u.User == "agent-short" {
			password = "password"
		}
		cost, err := bcrypt.Cost([]byte(u.Password))
		if err != nil || cost != expected {
			t.Fatalf("%s cost %d want %d: %v", u.User, cost, expected, err)
		}
		if bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(password)) != nil {
			t.Fatal("correct token rejected")
		}
		if bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(strings.Repeat("0", 40))) == nil {
			t.Fatal("wrong token accepted")
		}
	}
}
