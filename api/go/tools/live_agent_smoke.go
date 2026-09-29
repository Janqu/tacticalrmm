//go:build ignore

// Run from api/go: go run tools/live_agent_smoke.go
// Creates one clearly marked synthetic agent; never installs software or issues commands.
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

const base = "http://localhost:8088"

var client = &http.Client{Timeout: 10 * time.Second}

func request(method, path, token string, payload, out any) error {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequest(method, base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Token "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: connection failed", method, path)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
	}
	return nil
}

func run() error {
	env, err := os.Open(filepath.Join("..", "..", ".env"))
	if err != nil {
		return errors.New("cannot open root .env; run from api/go")
	}
	values := map[string]string{}
	scanner := bufio.NewScanner(env)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if ok {
			values[key] = strings.Trim(value, "\"'")
		}
	}
	scanErr := scanner.Err()
	env.Close()
	if scanErr != nil {
		return errors.New("cannot read .env")
	}
	if values["ROOT_USER"] == "" || values["BOOTSTRAP_ADMIN_PASSWORD"] == "" {
		return errors.New("missing local bootstrap credentials")
	}
	var login struct {
		Token string `json:"token"`
	}
	if err := request("POST", "/api/v2/checkcreds/", "", map[string]any{"username": values["ROOT_USER"], "password": values["BOOTSTRAP_ADMIN_PASSWORD"]}, &login); err != nil {
		return err
	}
	if login.Token == "" {
		return errors.New("login did not return a token; two-factor authentication may be enabled")
	}
	fmt.Println("PASS dashboard login")
	var installer struct {
		Command string `json:"cmd"`
	}
	if err := request("POST", "/api/agents/installer/", login.Token, map[string]any{"installMethod": "manual", "client": 1, "site": 1, "expires": 1, "agenttype": "workstation", "plat": "windows", "goarch": "amd64"}, &installer); err != nil {
		return err
	}
	match := regexp.MustCompile(`-auth (qdti1\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)`).FindStringSubmatch(installer.Command)
	if len(match) != 2 {
		return errors.New("installer command missing scoped token")
	}
	fmt.Println("PASS scoped installer generation")
	if err := request("POST", "/api/v3/installer/", match[1], map[string]any{"version": "2.11.0"}, nil); err != nil {
		return err
	}
	fmt.Println("PASS installer handshake")
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	id := "qdt-smoke-" + hex.EncodeToString(nonce)
	hostname := "QDT-SYNTHETIC-TEST-" + time.Now().UTC().Format("20060102-150405")
	var agent struct {
		Token string `json:"token"`
	}
	if err := request("POST", "/api/v3/newagent/", match[1], map[string]any{"agent_id": id, "hostname": hostname, "site": 1, "monitoring_type": "workstation", "plat": "windows", "goarch": "amd64", "description": "Synthetic enrollment/heartbeat smoke test. No installed agent and no commands executed."}, &agent); err != nil {
		return err
	}
	if agent.Token == "" {
		return errors.New("registration returned no token")
	}
	fmt.Println("PASS registration (synthetic test device retained)")
	var conn *nats.Conn
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		conn, err = nats.Connect("ws://localhost:8088", nats.ProxyPath("natsws"), nats.UserInfo(id, agent.Token), nats.NoReconnect(), nats.Timeout(time.Second))
		if err == nil {
			break
		}
	}
	if err != nil {
		return errors.New("NATS websocket credential provisioning failed")
	}
	defer conn.Close()
	fmt.Println("PASS provisioned agent NATS websocket login")
	var payload []byte
	sent := time.Now().UTC()
	if err := codec.NewEncoderBytes(&payload, new(codec.MsgpackHandle)).Encode(map[string]any{"agent_id": id, "version": "2.11.0"}); err != nil {
		return err
	}
	if err := conn.PublishRequest(id, "agent-hello", payload); err != nil {
		return errors.New("heartbeat publish failed")
	}
	if err := conn.FlushTimeout(3 * time.Second); err != nil {
		return errors.New("heartbeat flush failed")
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(300 * time.Millisecond) {
		var agents []struct {
			ID       string `json:"agent_id"`
			Version  string `json:"version"`
			LastSeen string `json:"last_seen"`
		}
		if err := request("GET", "/api/agents/?client=1", login.Token, nil, &agents); err != nil {
			return err
		}
		for _, a := range agents {
			if a.ID == id && a.Version == "2.11.0" {
				seen, err := time.Parse(time.RFC3339Nano, a.LastSeen)
				if err == nil && !seen.Before(sent.Add(-time.Second)) {
					fmt.Println("PASS dashboard reflects heartbeat version and last_seen")
					return nil
				}
			}
		}
	}
	return errors.New("heartbeat was not reflected in dashboard")
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL", err)
		os.Exit(1)
	}
}
