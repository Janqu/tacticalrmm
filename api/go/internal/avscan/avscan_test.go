package avscan

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// EICAR is assembled at runtime so the repository itself never carries the test signature.
func EICAR() []byte {
	return []byte(`X5O!P%@AP[4\PZX54(P^)7CC)7}$` + "EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*")
}

// fakeClamd speaks the INSTREAM subset clamd offers and flags the EICAR signature.
func fakeClamd(t *testing.T, network, address string, limit int) string {
	t.Helper()
	ln, err := net.Listen(network, address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				command := make([]byte, len("zINSTREAM\x00"))
				if _, err := io.ReadFull(conn, command); err != nil || string(command) != "zINSTREAM\x00" {
					conn.Write([]byte("UNKNOWN COMMAND\x00"))
					return
				}
				var data bytes.Buffer
				for {
					var size [4]byte
					if _, err := io.ReadFull(conn, size[:]); err != nil {
						return
					}
					n := binary.BigEndian.Uint32(size[:])
					if n == 0 {
						break
					}
					if data.Len()+int(n) > limit {
						conn.Write([]byte("INSTREAM size limit exceeded. ERROR\x00"))
						return
					}
					if _, err := io.CopyN(&data, conn, int64(n)); err != nil {
						return
					}
				}
				if bytes.Contains(data.Bytes(), EICAR()) {
					conn.Write([]byte("stream: Win.Test.EICAR_HDB-1 FOUND\x00"))
					return
				}
				conn.Write([]byte("stream: OK\x00"))
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func TestScanTCP(t *testing.T) {
	addr := fakeClamd(t, "tcp", "127.0.0.1:0", 1<<20)
	t.Setenv("QDT_CLAMD_ADDR", "tcp:"+addr)
	t.Setenv("QDT_CLAMD_MAX_BYTES", "2097152")
	s, err := FromEnv()
	if err != nil || s == nil || s.Network != "tcp" || s.MaxBytes != 2<<20 {
		t.Fatalf("env: %+v %v", s, err)
	}
	ctx := context.Background()
	if r := s.Scan(ctx, []byte("harmless text")); r.Status != Clean {
		t.Fatalf("clean: %+v", r)
	}
	// EICAR inside a larger file, split across INSTREAM chunks.
	big := append(bytes.Repeat([]byte("a"), chunkBytes-10), EICAR()...)
	if r := s.Scan(ctx, big); r.Status != Infected || r.Signature != "Win.Test.EICAR_HDB-1" {
		t.Fatalf("eicar: %+v", r)
	}
	// clamd's own StreamMaxLength answer.
	if r := s.Scan(ctx, make([]byte, 1<<20+1)); r.Status != TooLarge {
		t.Fatalf("clamd limit: %+v", r)
	}
	// Our own limit is checked before connecting.
	if r := s.Scan(ctx, make([]byte, 2<<20+1)); r.Status != TooLarge {
		t.Fatalf("local limit: %+v", r)
	}
}

func TestScanUnix(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "clamd.sock")
	fakeClamd(t, "unix", socket, 1<<20)
	t.Setenv("QDT_CLAMD_ADDR", socket)
	s, err := FromEnv()
	if err != nil || s.Network != "unix" {
		t.Fatalf("env: %+v %v", s, err)
	}
	if r := s.Scan(context.Background(), EICAR()); r.Status != Infected {
		t.Fatalf("eicar: %+v", r)
	}
}

func TestScanFailsSoft(t *testing.T) {
	var none *Scanner
	if r := none.Scan(context.Background(), []byte("x")); r.Status != Unscanned || none.Configured() {
		t.Fatalf("nil scanner: %+v", r)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	down := &Scanner{Network: "tcp", Address: addr, MaxBytes: 1 << 20, Timeout: time.Second}
	if r := down.Scan(context.Background(), []byte("x")); r.Status != Unscanned {
		t.Fatalf("down: %+v", r)
	}
	// A clamd that never answers must not hang the caller.
	silent, _ := net.Listen("tcp", "127.0.0.1:0")
	defer silent.Close()
	go func() {
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			go io.Copy(io.Discard, c)
		}
	}()
	slow := &Scanner{Network: "tcp", Address: silent.Addr().String(), MaxBytes: 1 << 20, Timeout: 200 * time.Millisecond}
	start := time.Now()
	if r := slow.Scan(context.Background(), []byte("x")); r.Status != Unscanned || time.Since(start) > 2*time.Second {
		t.Fatalf("silent: %+v after %s", r, time.Since(start))
	}
	t.Setenv("QDT_CLAMD_ADDR", "")
	if s, err := FromEnv(); s != nil || err != nil {
		t.Fatal("empty address must disable scanning")
	}
	t.Setenv("QDT_CLAMD_ADDR", "no-port")
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "QDT_CLAMD_ADDR") {
		t.Fatal("invalid address accepted")
	}
}
