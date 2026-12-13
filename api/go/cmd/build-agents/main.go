// Command build-agents builds local QDT downloads, optionally signing Windows.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var targets = [][2]string{
	{"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"},
	{"windows", "386"}, {"darwin", "amd64"}, {"darwin", "arm64"},
	{"freebsd", "amd64"}, {"freebsd", "arm64"},
}

type signingConfig struct {
	tool, password, ca, timestamp string
	crl, tsaCRL                   string
	// Either a PKCS#12 file or a PKCS#11 token holds the key; a hardware
	// token cannot be exported to a PFX.
	pfx                     string
	module, certURI, keyURI string
	provider, engine        string
}

// keyArgs selects the key source for osslsigncode. The PIN or PFX password
// always travels through -readpass, never argv.
func (c *signingConfig) keyArgs() []string {
	if c.module == "" {
		return []string{"-pkcs12", c.pfx}
	}
	args := []string{"-pkcs11module", c.module, "-pkcs11cert", c.certURI, "-key", c.keyURI}
	if c.provider != "" {
		args = append(args, "-provider", c.provider)
	}
	if c.engine != "" {
		// The engine needs an explicit login to reach the private key.
		args = append(args, "-engine", c.engine, "-login")
	}
	return args
}

type buildConfig struct {
	signing   *signingConfig
	windowsUI bool
	version   string
	// updateKeys is embedded into the agent; with it the agent rejects
	// unsigned updates (see cmd/sign-agent-update).
	updateKeys string
}

// updatePublicKeys validates QDT_AGENT_UPDATE_PUBKEYS (comma-separated base64
// Ed25519 public keys). A typo here would make agents reject every update.
func updatePublicKeys() (string, error) {
	value := strings.TrimSpace(os.Getenv("QDT_AGENT_UPDATE_PUBKEYS"))
	if value == "" {
		// Ohne Schlüssel nimmt der Agent jedes Update mit passender SHA-256 an. Das muss
		// eine bewusste Entscheidung sein (lokale Testbuilds), kein vergessener Wert.
		if os.Getenv("QDT_AGENT_UPDATE_ALLOW_UNSIGNED") == "1" {
			return "", nil
		}
		return "", errors.New("QDT_AGENT_UPDATE_PUBKEYS is empty: agents built without it accept unsigned updates. Set the public key, or QDT_AGENT_UPDATE_ALLOW_UNSIGNED=1 for a local test build")
	}
	for _, key := range strings.Split(value, ",") {
		if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != ed25519.PublicKeySize {
			return "", errors.New("QDT_AGENT_UPDATE_PUBKEYS must hold comma-separated base64 Ed25519 public keys without spaces")
		}
	}
	return value, nil
}

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }

func run(args []string, out io.Writer) int {
	flags := flag.NewFlagSet("build-agents", flag.ContinueOnError)
	flags.SetOutput(out)
	source := flags.String("source", "../rmmagent", "agent source directory (run from the repository root)")
	snmpModule := flags.String("snmp-module", "api/go", "Go module containing ./cmd/snmp-probe; empty disables probe builds")
	output := flags.String("output", "docker/qdt-rmm/artifacts", "local artifact directory")
	windowsUI := flags.Bool("windows-ui", false, "build Windows agent artifacts with the optional Fyne installer UI")
	releaseVersion := flags.String("release-version", "", "build a complete signed immutable release, including Windows update packages")
	innoCompiler := flags.String("inno-compiler", "iscc", "Inno Setup compiler executable (or executable wrapper)")
	innoExtract := flags.String("innoextract", "innoextract", "Inno extractor executable for embedded client verification")
	setupModule := flags.String("windows-setup-module", "", "build only the signed Easy Setup from this Go module (e.g. api/go)")
	setupAPI := flags.String("setup-api", "https://api.q-dt.de", "HTTPS API origin pinned into Easy Setup")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(out, "Unexpected arguments.")
		return 2
	}
	signing, err := loadSigningConfig()
	if err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	if *setupModule != "" {
		if *releaseVersion != "" || *windowsUI {
			fmt.Fprintln(out, "Easy Setup must be built separately from agent releases and Windows UI builds.")
			return 2
		}
		manifest, err := buildWindowsSetup(*setupModule, *output, *setupAPI, signing)
		if err != nil {
			fmt.Fprintln(out, err)
			return 1
		}
		fmt.Fprintln(out, "Signed and verified Easy Setup prepared:", manifest)
		return 0
	}
	sourcePath, err := absolutePath(*source)
	if err != nil {
		fmt.Fprintln(out, "Cannot resolve source directory.")
		return 1
	}
	outputPath, err := absolutePath(*output)
	if err != nil {
		fmt.Fprintln(out, "Cannot resolve output directory.")
		return 1
	}
	if info, err := os.Stat(filepath.Join(sourcePath, "go.mod")); err != nil || !info.Mode().IsRegular() {
		fmt.Fprintln(out, "Agent source must contain go.mod.")
		return 1
	}
	var snmpPath string
	if strings.TrimSpace(*snmpModule) != "" {
		snmpPath, err = absolutePath(*snmpModule)
		if err != nil {
			fmt.Fprintln(out, "Cannot resolve SNMP probe module.")
			return 1
		}
		if info, err := os.Stat(filepath.Join(snmpPath, "go.mod")); err != nil || !info.Mode().IsRegular() {
			fmt.Fprintln(out, "SNMP probe module must contain go.mod.")
			return 1
		}
		if info, err := os.Stat(filepath.Join(snmpPath, "cmd", "snmp-probe")); err != nil || !info.IsDir() {
			fmt.Fprintln(out, "SNMP probe module must contain cmd/snmp-probe.")
			return 1
		}
	}
	if err := os.MkdirAll(outputPath, 0o755); err != nil {
		fmt.Fprintln(out, "Cannot create output directory.")
		return 1
	}
	updateKeys, err := updatePublicKeys()
	if err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	config := buildConfig{signing: signing, windowsUI: *windowsUI, updateKeys: updateKeys}
	if *releaseVersion != "" {
		config.version = *releaseVersion
		if err := buildRelease(sourcePath, outputPath, snmpPath, *innoCompiler, *innoExtract, config, out); err != nil {
			fmt.Fprintln(out, err)
			return 1
		}
		return 0
	}
	if config.windowsUI {
		for _, arch := range []string{"amd64", "386"} {
			if _, err := windowsUICCompiler(arch); err != nil {
				fmt.Fprintln(out, err)
				return 1
			}
		}
	}
	for _, target := range targets {
		name := artifactName(target[0], target[1])
		fmt.Fprintln(out, "Building", name)
		if err := buildAgent(sourcePath, outputPath, target[0], target[1], config); err != nil {
			fmt.Fprintf(out, "%s: %v; previous artifact retained.\n", name, err)
			return 1
		}
		status := "unsigned local build"
		if signing != nil && target[0] == "windows" {
			status = "signed and verified"
		}
		if config.windowsUI && target[0] == "windows" {
			status += ", Fyne installer UI"
		}
		fmt.Fprintf(out, "Built %s (%s)\n", name, status)
		if snmpPath == "" {
			continue
		}
		probeName := snmpProbeArtifactName(target[0], target[1])
		fmt.Fprintln(out, "Building", probeName)
		if err := buildSNMPProbe(snmpPath, outputPath, target[0], target[1]); err != nil {
			fmt.Fprintf(out, "%s: %v; previous artifact retained.\n", probeName, err)
			return 1
		}
		fmt.Fprintf(out, "Built %s (unsigned local build)\n", probeName)
	}
	return 0
}

func absolutePath(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	return filepath.Abs(path)
}

func loadSigningConfig() (*signingConfig, error) {
	pfx, password := os.Getenv("QDT_CODESIGN_PFX"), os.Getenv("QDT_CODESIGN_PASSWORD_FILE")
	module, cert := os.Getenv("QDT_CODESIGN_PKCS11_MODULE"), os.Getenv("QDT_CODESIGN_PKCS11_CERT")
	if pfx == "" && password == "" && module == "" && cert == "" {
		return nil, nil
	}
	token := module != "" || cert != ""
	switch {
	case token && pfx != "":
		return nil, errors.New("use either QDT_CODESIGN_PFX or the QDT_CODESIGN_PKCS11_* variables, not both")
	case token && (module == "" || cert == "" || password == ""):
		return nil, errors.New("token signing needs QDT_CODESIGN_PKCS11_MODULE, QDT_CODESIGN_PKCS11_CERT and QDT_CODESIGN_PASSWORD_FILE holding the token PIN")
	case !token && (pfx == "" || password == ""):
		return nil, errors.New("set both QDT_CODESIGN_PFX and QDT_CODESIGN_PASSWORD_FILE")
	}
	tool, err := exec.LookPath("osslsigncode")
	if err != nil {
		return nil, errors.New("Windows signing requires osslsigncode on PATH")
	}
	config := &signingConfig{tool: tool, pfx: pfx, password: password, ca: os.Getenv("QDT_CODESIGN_CA_FILE"),
		crl: os.Getenv("QDT_CODESIGN_CRL_FILE"), tsaCRL: os.Getenv("QDT_CODESIGN_TSA_CRL_FILE")}
	if token {
		if err := config.loadToken(module, cert); err != nil {
			return nil, err
		}
	}
	for _, file := range []struct {
		name string
		path *string
		// private: must be owner-only. named: may be an OpenSSL module name
		// instead of a path, and is then left alone.
		private, named bool
	}{
		{"pfx", &config.pfx, true, false}, {"password", &config.password, true, false},
		{"ca", &config.ca, false, false}, {"pkcs11 module", &config.module, false, false},
		{"signing CRL", &config.crl, false, false}, {"timestamp CRL", &config.tsaCRL, false, false},
		{"pkcs11 provider", &config.provider, false, true},
		{"pkcs11 engine", &config.engine, false, true},
	} {
		if *file.path == "" {
			continue
		}
		if file.named && !strings.ContainsRune(*file.path, os.PathSeparator) {
			continue
		}
		path, err := absolutePath(*file.path)
		if err != nil {
			return nil, fmt.Errorf("cannot resolve signing %s file", file.name)
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("signing %s file is missing or not regular", file.name)
		}
		if file.private && info.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("signing %s file must only be accessible to its owner (chmod 600)", file.name)
		}
		*file.path = path
	}
	config.timestamp = os.Getenv("QDT_CODESIGN_TIMESTAMP_URL")
	if _, set := os.LookupEnv("QDT_CODESIGN_TIMESTAMP_URL"); !set {
		config.timestamp = "http://timestamp.digicert.com"
	}
	u, err := url.Parse(config.timestamp)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("set a valid HTTP(S) RFC3161 timestamp URL without credentials")
	}
	return config, nil
}

// loadToken validates the PKCS#11 inputs. osslsigncode reaches a token
// through an OpenSSL 3 provider or the legacy engine, so one of them is
// required; neither is guessed.
func (c *signingConfig) loadToken(module, cert string) error {
	c.module, c.certURI = module, cert
	c.keyURI = os.Getenv("QDT_CODESIGN_PKCS11_KEY")
	c.provider, c.engine = os.Getenv("QDT_CODESIGN_PKCS11_PROVIDER"), os.Getenv("QDT_CODESIGN_PKCS11_ENGINE")
	if c.provider == "" && c.engine == "" {
		return errors.New("token signing needs QDT_CODESIGN_PKCS11_PROVIDER (an OpenSSL 3 pkcs11 provider) or QDT_CODESIGN_PKCS11_ENGINE")
	}
	if c.keyURI == "" {
		// The private key sits next to its certificate on the token.
		if strings.Contains(c.certURI, "type=cert") {
			c.keyURI = strings.Replace(c.certURI, "type=cert", "type=private", 1)
		} else {
			c.keyURI = c.certURI + ";type=private"
		}
	}
	for name, uri := range map[string]string{"certificate": c.certURI, "key": c.keyURI} {
		if !strings.HasPrefix(uri, "pkcs11:") {
			return fmt.Errorf("the PKCS#11 %s must be a pkcs11: URI", name)
		}
		if len(uri) > 1024 || strings.ContainsFunc(uri, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return fmt.Errorf("the PKCS#11 %s URI is malformed", name)
		}
	}
	return nil
}

func artifactName(platform, arch string) string {
	name := "qdt-rmm-agent-" + platform + "-" + arch
	if platform == "windows" {
		name += ".exe"
	}
	return name
}

func snmpProbeArtifactName(platform, arch string) string {
	name := "qdt-snmp-probe-" + platform + "-" + arch
	if platform == "windows" {
		name += ".exe"
	}
	return name
}

func buildAgent(source, output, platform, arch string, config buildConfig) error {
	// Stage outside the served directory, on the same filesystem as the output.
	tmp, err := os.MkdirTemp(filepath.Dir(output), ".build-*")
	if err != nil {
		return errors.New("cannot create build staging directory")
	}
	defer os.RemoveAll(tmp)
	name := artifactName(platform, arch)
	withSupport := platform == "windows" && hasSupportUI(source)
	if withSupport {
		cleanup, err := prepareSupportUI(source, tmp, arch, config.signing)
		if err != nil {
			return err
		}
		defer cleanup()
	}
	artifact := filepath.Join(tmp, name)
	ldflags := "-s -w"
	if config.version != "" {
		ldflags += " -X main.version=" + config.version
	}
	if config.updateKeys != "" {
		ldflags += " -X github.com/Janqu/qdt-rmm-agent/agent.updatePublicKeys=" + config.updateKeys
	}
	args := []string{"build", "-mod=readonly", "-trimpath", "-ldflags=" + ldflags, "-o", artifact}
	cgo := "0"
	tags := []string{}
	if withSupport {
		tags = append(tags, "supportui")
	}
	if config.windowsUI && platform == "windows" {
		tags = append(tags, "fyne")
		cgo = "1"
	}
	if len(tags) > 0 {
		args = append(args, "-tags", strings.Join(tags, ","))
	}
	args = append(args, ".")
	cmd := exec.Command("go", args...)
	cmd.Dir = source
	cmd.Env = append(os.Environ(), "GOOS="+platform, "GOARCH="+arch, "CGO_ENABLED="+cgo)
	if cgo == "1" {
		cc, err := windowsUICCompiler(arch)
		if err != nil {
			return err
		}
		cmd.Env = append(cmd.Env, "CC="+cc)
	}
	if err := cmd.Run(); err != nil {
		return errors.New("Go build failed (check compiler, dependencies and source)")
	}
	if config.signing != nil && platform == "windows" {
		signed := filepath.Join(tmp, "signed-"+name)
		if err := signWindowsArtifact(artifact, signed, config.signing); err != nil {
			return err
		}
		artifact = signed
	}
	if err := os.Rename(artifact, filepath.Join(output, name)); err != nil {
		return errors.New("cannot publish built artifact")
	}
	return nil
}

func windowsUICCompiler(arch string) (string, error) {
	if cc := strings.TrimSpace(os.Getenv("CC")); cc != "" {
		if _, err := exec.LookPath(cc); err == nil {
			return cc, nil
		}
		return "", fmt.Errorf("Windows UI build requires CC=%s on PATH", cc)
	}
	candidates := []string{"x86_64-w64-mingw32-gcc"}
	if arch == "386" {
		candidates = []string{"i686-w64-mingw32-gcc"}
	}
	for _, name := range candidates {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("Windows UI build requires a Windows CGO compiler: set CC or install mingw-w64")
}

func buildSNMPProbe(module, output, platform, arch string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(output), ".build-*")
	if err != nil {
		return errors.New("cannot create build staging directory")
	}
	defer os.RemoveAll(tmp)
	name := snmpProbeArtifactName(platform, arch)
	artifact := filepath.Join(tmp, name)
	cmd := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-ldflags=-s -w", "-o", artifact, "./cmd/snmp-probe")
	cmd.Dir = module
	cmd.Env = append(os.Environ(), "GOOS="+platform, "GOARCH="+arch, "CGO_ENABLED=0")
	if err := cmd.Run(); err != nil {
		return errors.New("Go build failed (check compiler, dependencies and source)")
	}
	if err := os.Rename(artifact, filepath.Join(output, name)); err != nil {
		return errors.New("cannot publish built artifact")
	}
	return nil
}

func signWindowsArtifact(input, output string, config *signingConfig) error {
	// Never pass password contents in argv or expose signing-tool output.
	args := append([]string{"sign"}, config.keyArgs()...)
	args = append(args, "-readpass", config.password, "-h", "sha256", "-n", "QDT RMM Agent",
		"-ts", config.timestamp, "-in", input, "-out", output)
	if err := exec.Command(config.tool, args...).Run(); err != nil {
		return errors.New("Windows signing failed")
	}
	return verifyWindowsSignature(output, config)
}

func verifyWindowsSignature(file string, config *signingConfig) error {
	args := []string{"verify", "-in", file}
	if config.ca != "" {
		args = append(args, "-CAfile", config.ca)
	}
	if config.crl != "" {
		args = append(args, "-CRLfile", config.crl)
	}
	if config.tsaCRL != "" {
		args = append(args, "-TSA-CRLfile", config.tsaCRL)
	}
	if err := exec.Command(config.tool, args...).Run(); err != nil {
		return errors.New("Windows signature verification failed")
	}
	return nil
}

type releaseArtifact struct {
	File          string `json:"file"`
	SHA256        string `json:"sha256"`
	PayloadFile   string `json:"payload_file,omitempty"`
	PayloadSHA256 string `json:"payload_sha256,omitempty"`
}

func releaseFileHash(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", errors.New("release artifact is missing, empty, or not a regular file")
	}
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

func releaseNumericVersion(version string) (string, error) {
	parts := regexp.MustCompile(`^([0-9]{1,5})\.([0-9]{1,5})\.([0-9]{1,5})(?:-qdt([0-9]{1,5}))?$`).FindStringSubmatch(version)
	if parts == nil {
		return "", errors.New("release version must be MAJOR.MINOR.PATCH or MAJOR.MINOR.PATCH-qdtREVISION")
	}
	for i := 1; i < len(parts); i++ {
		if parts[i] == "" {
			parts[i] = "0"
		}
		n, _ := strconv.Atoi(parts[i])
		if n > 65535 || strconv.Itoa(n) != parts[i] {
			return "", errors.New("release version components must be canonical numbers from 0 through 65535")
		}
	}
	return strings.Join(parts[1:], "."), nil
}

func buildRelease(source, output, snmp, compiler, extractor string, config buildConfig, out io.Writer) error {
	numericVersion, err := releaseNumericVersion(config.version)
	if err != nil {
		return err
	}
	if config.signing == nil {
		return errors.New("release builds require Windows signing configuration; unsigned local builds cannot produce a release")
	}
	for _, tool := range []string{compiler, extractor} {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("release tool unavailable: %s", tool)
		}
	}
	if info, err := os.Stat(filepath.Join(source, "build", "setup.iss")); err != nil || !info.Mode().IsRegular() {
		return errors.New("release source must contain build/setup.iss")
	}
	for _, path := range []string{source, output} {
		if strings.ContainsAny(path, "\"\r\n") {
			return errors.New("release paths cannot contain quotes or line breaks")
		}
	}
	destination := filepath.Join(output, config.version)
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		return errors.New("release destination already exists or cannot be inspected; releases are immutable")
	}
	lock := filepath.Join(output, ".release-"+config.version+".lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		return errors.New("cannot acquire release build lock")
	}
	defer os.Remove(lock)
	stage, err := os.MkdirTemp(output, ".release-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	manifest := struct {
		Version   string            `json:"version"`
		Artifacts []releaseArtifact `json:"artifacts"`
	}{Version: config.version}
	add := func(name string) (releaseArtifact, error) {
		hash, err := releaseFileHash(filepath.Join(stage, name))
		return releaseArtifact{File: name, SHA256: hash}, err
	}
	for _, target := range targets {
		platform, arch := target[0], target[1]
		fmt.Fprintf(out, "Building release client %s/%s\n", platform, arch)
		if err := buildAgent(source, stage, platform, arch, config); err != nil {
			return err
		}
		name := artifactName(platform, arch)
		if platform == "windows" {
			versioned := "qdt-rmm-agent-" + config.version + "-windows-" + arch + ".exe"
			if err := os.Rename(filepath.Join(stage, name), filepath.Join(stage, versioned)); err != nil {
				return err
			}
			name = versioned
		}
		client, err := add(name)
		if err != nil {
			return err
		}
		manifest.Artifacts = append(manifest.Artifacts, client)
		// The probe is built first so the Windows setup can bundle it.
		probeFile := ""
		if snmp != "" {
			if err := buildSNMPProbe(snmp, stage, platform, arch); err != nil {
				return err
			}
			probeFile = snmpProbeArtifactName(platform, arch)
			if platform == "windows" {
				file := filepath.Join(stage, probeFile)
				if err := signWindowsArtifact(file, file+".signed", config.signing); err != nil {
					return err
				}
				if err := os.Rename(file+".signed", file); err != nil {
					return err
				}
			}
			probe, err := add(probeFile)
			if err != nil {
				return err
			}
			manifest.Artifacts = append(manifest.Artifacts, probe)
		}
		if platform == "windows" {
			update, err := buildWindowsUpdate(source, stage, arch, numericVersion, compiler, extractor, client, probeFile, config)
			if err != nil {
				return err
			}
			manifest.Artifacts = append(manifest.Artifacts, update)
		}
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "manifest.json"), append(data, '\n'), 0o644); err != nil {
		return err
	}
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		return errors.New("release destination appeared during build; refusing replacement")
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return err
	}
	if err := os.Rename(stage, destination); err != nil {
		return err
	}
	fmt.Fprintf(out, "Complete signed release prepared: %s\nUpload and verify it before changing the active RMM version.\n", destination)
	return nil
}

func buildWindowsUpdate(source, stage, arch, numericVersion, compiler, extractor string, client releaseArtifact, probeFile string, config buildConfig) (releaseArtifact, error) {
	var result releaseArtifact
	work, err := os.MkdirTemp(filepath.Dir(stage), ".inno-*")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(work)
	base := "tacticalagent-v" + config.version + "-windows-" + arch
	args := []string{"/DAgentSource=" + filepath.Join(stage, client.File), "/DAgentVersion=" + config.version,
		"/DAgentArch=" + arch, "/DVersionInfoVersion=" + numericVersion, "/DOutputDir=" + work, "/DOutputBaseFilename=" + base}
	if hasSupportUI(source) {
		args = append(args, "/DBundledSupportUI=1")
	}
	// setup.iss (agent repository) installs the probe into {app} when defined.
	if probeFile != "" {
		args = append(args, "/DSNMPProbeSource="+filepath.Join(stage, probeFile))
	}
	args = append(args, filepath.Join(source, "build", "setup.iss"))
	if err := exec.Command(compiler, args...).Run(); err != nil {
		return result, errors.New("Inno update packaging failed")
	}
	file := base + ".exe"
	signed := filepath.Join(stage, file)
	if err := signWindowsArtifact(filepath.Join(work, file), signed, config.signing); err != nil {
		return result, err
	}
	extracted := filepath.Join(work, "extracted")
	if err := exec.Command(extractor, "-e", "-t", "-s", "-d", extracted, signed).Run(); err != nil {
		return result, errors.New("cannot verify/extract signed update package; check archive integrity and Inno/extractor format compatibility")
	}
	payloadHash, err := releaseFileHash(filepath.Join(extracted, "app", "tacticalrmm.exe"))
	if err != nil || payloadHash != client.SHA256 {
		return result, errors.New("update package does not contain the exact signed installation client")
	}
	// Check again after packaging so neither path can silently diverge.
	currentHash, err := releaseFileHash(filepath.Join(stage, client.File))
	if err != nil || currentHash != client.SHA256 {
		return result, errors.New("installation client changed during update packaging")
	}
	hash, err := releaseFileHash(signed)
	if err != nil {
		return result, err
	}
	return releaseArtifact{File: file, SHA256: hash, PayloadFile: client.File, PayloadSHA256: client.SHA256}, nil
}

func buildWindowsSetup(module, output, api string, signing *signingConfig) (string, error) {
	if signing == nil {
		return "", errors.New("Easy Setup requires Windows signing configuration")
	}
	api = strings.TrimRight(api, "/")
	u, err := url.Parse(api)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || api != "https://"+u.Host ||
		strings.Trim(api, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:/.-[]") != "" {
		return "", errors.New("Easy Setup requires an HTTPS API origin without credentials, path, query or fragment")
	}
	module, err = absolutePath(module)
	if err != nil {
		return "", errors.New("cannot resolve Easy Setup module")
	}
	for _, file := range []string{"go.mod", "cmd/windows-setup/main_windows.go", "cmd/windows-setup/setup.go"} {
		if info, err := os.Stat(filepath.Join(module, file)); err != nil || !info.Mode().IsRegular() {
			return "", errors.New("Easy Setup module must contain go.mod and cmd/windows-setup sources")
		}
	}
	output, err = absolutePath(output)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(output, 0755); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(filepath.Dir(output), ".setup-build-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	unsigned := filepath.Join(stage, "unsigned.exe")
	signed := filepath.Join(stage, "QDT-Setup.exe")
	command := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-ldflags=-s -w -X main.setupAPI="+api, "-o", unsigned, "./cmd/windows-setup")
	command.Dir = module
	command.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	if err := command.Run(); err != nil {
		return "", errors.New("Easy Setup Go build failed; previous setup retained")
	}
	if err := signWindowsArtifact(unsigned, signed, signing); err != nil {
		return "", err
	}
	if err := os.Remove(unsigned); err != nil {
		return "", err
	}
	hash, err := releaseFileHash(signed)
	if err != nil {
		return "", err
	}
	destination := filepath.Join(output, "setup-"+hash)
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		return "", errors.New("Easy Setup destination already exists or cannot be checked; existing setup retained")
	}
	manifest, err := json.MarshalIndent(map[string]string{
		"api": api, "WINDOWS_SETUP_FILE": filepath.Join(destination, "QDT-Setup.exe"), "WINDOWS_SETUP_SHA256": hash,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, "setup.json"), append(manifest, '\n'), 0644); err != nil {
		return "", err
	}
	if err := os.Chmod(signed, 0644); err != nil {
		return "", err
	}
	if err := os.Chmod(stage, 0755); err != nil {
		return "", err
	}
	if err := os.Rename(stage, destination); err != nil {
		return "", errors.New("cannot publish Easy Setup; previous setup retained")
	}
	return filepath.Join(destination, "setup.json"), nil
}
