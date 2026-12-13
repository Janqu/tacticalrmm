// Command configure creates credentials for a fresh local Compose installation.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	output := flag.String("output", ".env", "new configuration file (relative to the current directory)")
	tlsOnly := flag.Bool("nats-tls-only", false, "create only nats-tls assets for an existing installation")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "Usage: configure [--output path]")
		os.Exit(2)
	}
	var err error
	if *tlsOnly {
		err = createNATSTLS(filepath.Join(filepath.Dir(*output), "nats-tls"))
	} else {
		err = configure(*output)
	}
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			fmt.Fprintln(os.Stderr, "Configuration already exists; credentials were not changed.")
		} else {
			fmt.Fprintln(os.Stderr, "Create configuration:", err)
		}
		os.Exit(1)
	}
	if *tlsOnly {
		fmt.Println("Created nats-tls assets. Set NATS_URL=tls://nats:4222 before enabling the remote proxy.")
		return
	}
	fmt.Printf("Created %s (0600). Login: admin, password: BOOTSTRAP_ADMIN_PASSWORD in that file.\n", *output)
}

func configure(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := createNATSTLS(filepath.Join(filepath.Dir(path), "nats-tls")); err != nil {
		return err
	}
	var content strings.Builder
	groupID := "0"
	if current, err := user.Current(); err == nil && current.Gid != "" {
		groupID = current.Gid
	}
	fmt.Fprintf(&content, "COMPOSE_PROJECT_NAME=qdt-rmm\nHTTP_PORT=8088\nBIND_ADDRESS=127.0.0.1\nPUBLIC_ORIGINS=http://localhost:8088,http://127.0.0.1:8088\nROOT_USER=admin\nNATS_URL=tls://nats:4222\nQDT_TLS_GID=%s\n", groupID)
	for _, secret := range []struct {
		key  string
		size int
	}{
		{"POSTGRES_PASSWORD", 32},
		{"POSTGRES_ADMIN_PASSWORD", 32},
		{"API_SECRET_KEY", 48},
		{"NATS_PASSWORD", 32},
		{"REDIS_PASSWORD", 32},
		{"BOOTSTRAP_ADMIN_PASSWORD", 24},
	} {
		value := make([]byte, secret.size)
		if _, err := rand.Read(value); err != nil {
			return fmt.Errorf("generate credentials: %w", err)
		}
		encoded := hex.EncodeToString(value)
		if secret.key == "BOOTSTRAP_ADMIN_PASSWORD" {
			encoded = base64.RawURLEncoding.EncodeToString(value)
		}
		fmt.Fprintf(&content, "%s=%s\n", secret.key, encoded)
	}

	file, err := os.CreateTemp(filepath.Dir(path), ".qdt-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	if _, err := file.WriteString(content.String()); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Publish the complete file exclusively, including against dangling symlinks
	// and concurrent creators. Rename would overwrite existing credentials.
	return os.Link(file.Name(), path)
}

func createNATSTLS(path string) error {
	// Compose may have created the bind-mount directory before migration.
	if info, err := os.Lstat(path); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return os.ErrExist
		}
		entries, err := os.ReadDir(path)
		if err != nil || len(entries) != 0 {
			return os.ErrExist
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(path), ".nats-tls-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o750); err != nil {
		return err
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	ca := &x509.Certificate{SerialNumber: randomSerial(), Subject: pkix.Name{CommonName: "QDT RMM NATS CA"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	if err := writePEM(filepath.Join(tmp, "ca.pem"), "CERTIFICATE", caDER, 0o644); err != nil {
		return err
	}
	if err := createLeaf(tmp, "server", "qdt-rmm-nats", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []string{"nats", "localhost"}, []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}, ca, caKey, now); err != nil {
		return err
	}
	if err := createLeaf(tmp, "api", "qdt-rmm-api", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil, nil, ca, caKey, now); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return os.ErrExist
		}
		return err
	}
	return nil
}

func createLeaf(dir, name, commonName string, usages []x509.ExtKeyUsage, dns []string, ips []net.IP, ca *x509.Certificate, caKey *ecdsa.PrivateKey, now time.Time) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	cert := &x509.Certificate{SerialNumber: randomSerial(), Subject: pkix.Name{CommonName: commonName}, DNSNames: dns, IPAddresses: ips, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(2, 0, 0), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: usages}
	der, err := x509.CreateCertificate(rand.Reader, cert, ca, &key.PublicKey, caKey)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := writePEM(filepath.Join(dir, name+".pem"), "CERTIFICATE", der, 0o644); err != nil {
		return err
	}
	return writePEM(filepath.Join(dir, name+"-key.pem"), "PRIVATE KEY", keyDER, 0o600)
}

func randomSerial() *big.Int {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil || serial.Sign() == 0 {
		return big.NewInt(time.Now().UnixNano())
	}
	return serial
}

func writePEM(path, kind string, der []byte, mode os.FileMode) error {
	if mode == 0o600 {
		mode = 0o640 // mounted containers receive only the creator's supplemental group
	}
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), mode)
}
