// Command build-agents builds local QDT downloads, optionally signing Windows.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var targets = [][2]string{
	{"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"},
	{"windows", "386"}, {"darwin", "amd64"}, {"darwin", "arm64"},
}

type signingConfig struct {
	tool, password, ca, timestamp string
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
}

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }

func run(args []string, out io.Writer) int {
	flags := flag.NewFlagSet("build-agents", flag.ContinueOnError)
	flags.SetOutput(out)
	source := flags.String("source", "../rmmagent", "agent source directory (run from the repository root)")
	snmpModule := flags.String("snmp-module", "api/go", "Go module containing ./cmd/snmp-probe; empty disables probe builds")
	output := flags.String("output", "docker/qdt-rmm/artifacts", "local artifact directory")
	windowsUI := flags.Bool("windows-ui", false, "build Windows agent artifacts with the optional Fyne installer UI")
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
	config := buildConfig{signing: signing, windowsUI: *windowsUI}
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
	config := &signingConfig{tool: tool, pfx: pfx, password: password, ca: os.Getenv("QDT_CODESIGN_CA_FILE")}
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
	artifact := filepath.Join(tmp, name)
	args := []string{"build", "-mod=readonly", "-trimpath", "-ldflags=-s -w", "-o", artifact}
	cgo := "0"
	if config.windowsUI && platform == "windows" {
		args = append(args, "-tags", "fyne")
		cgo = "1"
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
		// Never pass password contents in argv or expose signing-tool output.
		sign := append([]string{"sign"}, config.signing.keyArgs()...)
		sign = append(sign, "-readpass", config.signing.password,
			"-h", "sha256", "-n", "QDT RMM Agent", "-ts", config.signing.timestamp, "-in", artifact, "-out", signed)
		if err := exec.Command(config.signing.tool, sign...).Run(); err != nil {
			return errors.New("Windows signing failed")
		}
		args := []string{"verify", "-in", signed}
		if config.signing.ca != "" {
			args = append(args, "-CAfile", config.signing.ca)
		}
		if err := exec.Command(config.signing.tool, args...).Run(); err != nil {
			return errors.New("Windows signature verification failed")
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
