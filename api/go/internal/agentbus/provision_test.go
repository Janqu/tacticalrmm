package agentbus

import (
	"encoding/json"
	"fmt"
	"github.com/nats-io/nats.go"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestProvisionerScopeRotationAndRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	p, err := NewProvisioner(path, "service", "service-password")
	if err != nil {
		t.Fatal(err)
	}
	read := func() []brokerUser {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var config struct {
			Authorization struct {
				Users []brokerUser `json:"users"`
			} `json:"authorization"`
		}
		if err := json.Unmarshal(data, &config); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("credentials must be mode0600")
		}
		return config.Authorization.Users
	}
	creds := []brokerCredential{{AgentID: "agent-a", Token: "token-a"}, {AgentID: "agent-b", Token: "token-b"}, {AgentID: "evil.*", Token: "token"}, {AgentID: "_INBOX.hijack", Token: "token"}}
	if err := p.write(creds); err != nil {
		t.Fatal(err)
	}
	users := read()
	if len(users) != 3 || users[0].Permissions != nil {
		t.Fatalf("unexpected users: %d", len(users))
	}
	for _, u := range users[1:] {
		perm := u.Permissions
		// Agents without <id>.checkin keep publishing telemetry on <id>.
		if want := []string{u.User, u.User + ".checkin", u.User + ".terminal.*", u.User + ".remote.*", u.User + ".cmdoutput.*", "_INBOX." + u.User + ".>"}; !slices.Equal(perm.Publish, want) || len(perm.Subscribe) != 1 || perm.Subscribe[0] != u.User {
			t.Fatalf("cross-agent permissions: %v", perm.Publish)
		}
	}
	if err := bcrypt.CompareHashAndPassword([]byte(users[1].Password), []byte("token-a")); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	if err := p.write(creds); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) {
		t.Fatal("unchanged sync rewrote file")
	}
	if err := p.write([]brokerCredential{{AgentID: "agent-a", Token: "rotated"}}); err != nil {
		t.Fatal(err)
	}
	users = read()
	if len(users) != 2 || len(p.hashes) != 2 {
		t.Fatal("revoked agent retained")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(users[1].Password), []byte("rotated")); err != nil {
		t.Fatal(err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(users[1].Password), []byte("token-a")); err == nil {
		t.Fatal("old token retained")
	}
	if err := p.write(nil); err != nil {
		t.Fatal(err)
	}
	if len(read()) != 1 {
		t.Fatal("deleted agents retained")
	}
}

// Opt-in Docker test uses its own temporary broker and random loopback port.
func TestProvisionerBroker(t *testing.T) {
	if os.Getenv("QDT_NATS_DOCKER_TEST") != "1" {
		t.Skip("set QDT_NATS_DOCKER_TEST=1")
	}
	dir := t.TempDir()
	p, err := NewProvisioner(filepath.Join(dir, "auth.json"), "service", "service-secret")
	if err != nil {
		t.Fatal(err)
	}
	creds := []brokerCredential{{AgentID: "agent-a", Token: "token-a"}, {AgentID: "agent-b", Token: "token-b"}}
	if err := p.write(creds); err != nil {
		t.Fatal(err)
	}
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("rtk", append([]string{"proxy", "docker"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	name := fmt.Sprintf("qdt-nats-provision-test-%d", time.Now().UnixNano())
	docker("run", "-d", "--name", name, "-p", "127.0.0.1::4222", "-v", dir+":/config:ro", "nats:2.11-alpine", "-c", "/config/auth.json")
	t.Cleanup(func() { exec.Command("rtk", "proxy", "docker", "rm", "-f", name).Run() })
	t.Log(docker("logs", name))
	address := docker("port", name, "4222/tcp")
	connect := func(user, password string) (*nats.Conn, error) {
		return nats.Connect("nats://"+address, nats.UserInfo(user, password), nats.NoReconnect(), nats.Timeout(time.Second))
	}
	var service *nats.Conn
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		service, err = connect("service", "service-secret")
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	a, err := connect("agent-a", "token-a")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if c, err := connect("agent-a", "wrong"); err == nil {
		c.Close()
		t.Fatal("wrong password accepted")
	}
	sub, err := service.SubscribeSync("agent-a")
	if err != nil {
		t.Fatal(err)
	}
	service.Flush()
	a.PublishRequest("agent-a", "agent-hello", []byte("hello"))
	a.Flush()
	msg, err := sub.NextMsg(time.Second)
	if err != nil || msg.Reply != "agent-hello" {
		t.Fatal("self telemetry failed", err)
	}
	sub.Unsubscribe()
	a.Subscribe("agent-a", func(m *nats.Msg) { a.Publish(m.Reply, []byte("reply")) })
	a.Flush()
	// The server replies via its per-agent inbox (Client.requestBytes); agents may not publish elsewhere in _INBOX.
	replies, err := service.SubscribeSync("_INBOX.agent-a.rpc1")
	if err != nil {
		t.Fatal(err)
	}
	service.PublishRequest("agent-a", "_INBOX.agent-a.rpc1", []byte("rpc"))
	response, err := replies.NextMsg(time.Second)
	if err != nil || string(response.Data) != "reply" {
		t.Fatal("RPC failed", err)
	}
	// Streamed command output (agent command.go) reaches the server's subscription.
	output, err := service.SubscribeSync("agent-a.cmdoutput.abc1")
	if err != nil {
		t.Fatal(err)
	}
	service.Flush()
	a.Publish("agent-a.cmdoutput.abc1", []byte("line"))
	a.Flush()
	if msg, err := output.NextMsg(time.Second); err != nil || string(msg.Data) != "line" {
		t.Fatal("command output not delivered", err)
	}
	output.Unsubscribe()
	denied := make(chan error, 4)
	a.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { denied <- err })
	a.Subscribe("agent-b", func(*nats.Msg) {})
	a.Publish("agent-b", []byte("forbidden"))
	a.Flush()
	for i := 0; i < 2; i++ {
		select {
		case <-denied:
		case <-time.After(time.Second):
			t.Fatal("cross-agent operation not rejected")
		}
	}
	if err := p.write(creds[1:]); err != nil {
		t.Fatal(err)
	}
	docker("kill", "--signal=HUP", name)
	revoked := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		c, err := connect("agent-a", "token-a")
		if err != nil {
			revoked = true
			break
		}
		c.Close()
	}
	if !revoked {
		t.Fatal("revoked credential accepted")
	}
	b, err := connect("agent-b", "token-b")
	if err != nil {
		t.Fatal("surviving credential rejected", err)
	}
	b.Close()
}

// An agent that checks in on <id>.checkin must not publish on <id>: that is
// its own RPC subject, and a local user with the token could send it rawcmd.
func TestAgentPublishStrict(t *testing.T) {
	p := &Provisioner{}
	legacy, current := brokerCredential{AgentID: "a"}, brokerCredential{AgentID: "b", CheckinSubject: true}
	for _, c := range []struct {
		mode       string
		cred       brokerCredential
		ownSubject bool
	}{{"", legacy, true}, {"", current, false}, {"off", current, true}, {"all", legacy, false}} {
		p.StrictPublish = c.mode
		publish := agentPublish(c.cred.AgentID, p.strict(c.cred))
		if slices.Contains(publish, c.cred.AgentID) != c.ownSubject || !slices.Contains(publish, c.cred.AgentID+".checkin") ||
			!slices.Contains(publish, c.cred.AgentID+".cmdoutput.*") || slices.Contains(publish, "_INBOX.>") {
			t.Fatalf("mode %q %+v: %v", c.mode, c.cred, publish)
		}
	}
}

func TestProvisionerUsesStoredHash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	p, err := NewProvisioner(path, "svc", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := bcrypt.GenerateFromPassword([]byte("new-token"), bcrypt.MinCost)
	// A hashed row has no plaintext; a row with neither is skipped.
	creds := []brokerCredential{{AgentID: "agent-a", Hash: string(stored)}, {AgentID: "agent-b"}, {AgentID: "agent-c", Hash: "not-bcrypt"}}
	if err := p.write(creds); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var config struct {
		Authorization struct {
			Users []brokerUser `json:"users"`
		} `json:"authorization"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	users := config.Authorization.Users
	if len(users) != 2 || users[1].User != "agent-a" || users[1].Password != string(stored) {
		t.Fatalf("unexpected users %+v", users)
	}
}
