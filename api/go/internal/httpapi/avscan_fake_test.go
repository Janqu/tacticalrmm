package httpapi

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/avscan"
)

// testEICAR is assembled at runtime so the repository never carries the signature.
func testEICAR() []byte {
	return []byte(`X5O!P%@AP[4\PZX54(P^)7CC)7}$` + "EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*")
}

// fakeClamd answers INSTREAM like clamd and reports the EICAR test signature.
func fakeClamd(t *testing.T) *avscan.Scanner {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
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
				command := make([]byte, 10)
				if _, err := io.ReadFull(conn, command); err != nil || string(command) != "zINSTREAM\x00" {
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
					if _, err := io.CopyN(&data, conn, int64(n)); err != nil {
						return
					}
				}
				if bytes.Contains(data.Bytes(), testEICAR()) {
					conn.Write([]byte("stream: Eicar-Test-Signature FOUND\x00"))
					return
				}
				conn.Write([]byte("stream: OK\x00"))
			}(conn)
		}
	}()
	return &avscan.Scanner{Network: "tcp", Address: ln.Addr().String(), MaxBytes: 25 << 20, Timeout: 5 * time.Second}
}
