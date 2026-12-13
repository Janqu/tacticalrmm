// Command sign-agent-update creates the Ed25519 release key and signs the
// agent update artifacts of a release directory built by build-agents.
//
// Run it only on the offline release machine; the private key never belongs
// on the RMM server. Format and procedure: api/go/deploy/AGENT_RELEASES.md.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// signaturePrefix versions the signed message. The agent
// (rmmagent/agent/update_signature.go) builds exactly the same bytes.
const signaturePrefix = "qdt-agent-update-v1"

// updateMessage is the canonical signed message: the prefix and the five
// fields, each terminated by "\n". No field may contain a line break.
func updateMessage(version, goos, arch, sha256, file string) []byte {
	return []byte(strings.Join([]string{signaturePrefix, version, goos, arch, strings.ToLower(sha256), file}, "\n") + "\n")
}

var unixUpdatePattern = regexp.MustCompile(`^qdt-rmm-agent-(linux|darwin|freebsd)-(amd64|arm64)$`)

// updateTarget maps a manifest file to the platform that installs it as an
// update (same names as qdtAgentArtifactName in internal/httpapi).
func updateTarget(version, file string) (goos, arch string, ok bool) {
	if m := unixUpdatePattern.FindStringSubmatch(file); m != nil {
		return m[1], m[2], true
	}
	for _, arch := range []string{"amd64", "386"} {
		if file == "tacticalagent-v"+version+"-windows-"+arch+".exe" {
			return "windows", arch, true
		}
	}
	return "", "", false
}

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }

func run(args []string, out io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(out, "usage: sign-agent-update keygen -out FILE | sign -key FILE -release DIR")
		return 2
	}
	flags := flag.NewFlagSet("sign-agent-update "+args[0], flag.ContinueOnError)
	flags.SetOutput(out)
	var err error
	switch args[0] {
	case "keygen":
		path := flags.String("out", "", "new private key file (created with mode 0600, never overwritten)")
		if flags.Parse(args[1:]) != nil || *path == "" || flags.NArg() != 0 {
			return 2
		}
		var public string
		if public, err = generateKey(*path); err == nil {
			fmt.Fprintln(out, "Public key (QDT_AGENT_UPDATE_PUBKEYS):", public)
		}
	case "sign":
		key := flags.String("key", "", "private key file from keygen")
		release := flags.String("release", "", "release directory containing manifest.json")
		if flags.Parse(args[1:]) != nil || *key == "" || *release == "" || flags.NArg() != 0 {
			return 2
		}
		var signed int
		var public string
		if signed, public, err = signRelease(*key, *release); err == nil {
			fmt.Fprintf(out, "Signed %d update artifacts with public key %s\n", signed, public)
		}
	default:
		fmt.Fprintln(out, "unknown command:", args[0])
		return 2
	}
	if err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	return 0
}

func generateKey(path string) (string, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("cannot create key file (it must not exist yet): %w", err)
	}
	if _, err := file.WriteString(base64.StdEncoding.EncodeToString(private.Seed()) + "\n"); err != nil {
		file.Close()
		return "", err
	}
	return base64.StdEncoding.EncodeToString(public), file.Close()
}

func loadKey(path string) (ed25519.PrivateKey, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("private key file is missing or not regular")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("private key file must only be accessible to its owner (chmod 600)")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("private key file is malformed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// signRelease adds "signature" to every update artifact in manifest.json.
// It signs the hash of the file on disk, so a stale manifest entry fails.
func signRelease(keyPath, release string) (int, string, error) {
	key, err := loadKey(keyPath)
	if err != nil {
		return 0, "", err
	}
	manifestPath := filepath.Join(release, "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return 0, "", err
	}
	// Generic maps keep fields this tool does not know (payload metadata).
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return 0, "", errors.New("manifest.json is not valid JSON")
	}
	version, _ := manifest["version"].(string)
	artifacts, _ := manifest["artifacts"].([]any)
	if version == "" || strings.ContainsAny(version, "\r\n") || len(artifacts) == 0 {
		return 0, "", errors.New("manifest.json needs a version and artifacts")
	}
	signed := 0
	for _, item := range artifacts {
		artifact, _ := item.(map[string]any)
		file, _ := artifact["file"].(string)
		goos, arch, ok := updateTarget(version, file)
		if !ok {
			continue
		}
		listed, _ := artifact["sha256"].(string)
		actual, err := fileSHA256(filepath.Join(release, file))
		if err != nil || !strings.EqualFold(listed, actual) {
			return 0, "", fmt.Errorf("%s: file hash does not match manifest.json", file)
		}
		artifact["signature"] = base64.StdEncoding.EncodeToString(ed25519.Sign(key, updateMessage(version, goos, arch, actual, file)))
		signed++
	}
	if signed == 0 {
		return 0, "", errors.New("manifest.json lists no agent update artifacts")
	}
	data, err = json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return 0, "", err
	}
	tmp := manifestPath + ".signing"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return 0, "", err
	}
	if err := os.Rename(tmp, manifestPath); err != nil {
		os.Remove(tmp)
		return 0, "", err
	}
	return signed, base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)), nil
}
