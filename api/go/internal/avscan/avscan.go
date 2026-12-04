// Package avscan checks files with ClamAV through clamd's INSTREAM command.
package avscan

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Scan states stored with every attachment.
const (
	Pending   = "pending"
	Clean     = "clean"
	Infected  = "infected"
	Unscanned = "unscanned" // scanner not configured or failed
	TooLarge  = "too_large"
)

// Result is a verdict; Signature names the virus for Infected and the reason otherwise.
type Result struct {
	Status    string
	Signature string
}

// Scanner talks to one clamd. A nil *Scanner reports every file as Unscanned.
type Scanner struct {
	Network, Address string
	MaxBytes         int64
	Timeout          time.Duration
}

const chunkBytes = 64 << 10

// FromEnv reads QDT_CLAMD_ADDR ("unix:/run/clamav/clamd.ctl", "/path", "tcp:host:3310"
// or "host:3310"), QDT_CLAMD_MAX_BYTES (default 25 MiB, keep <= clamd StreamMaxLength)
// and QDT_CLAMD_TIMEOUT (default 60s). It returns nil when no address is set.
func FromEnv() (*Scanner, error) {
	addr := strings.TrimSpace(os.Getenv("QDT_CLAMD_ADDR"))
	if addr == "" {
		return nil, nil
	}
	s := &Scanner{MaxBytes: 25 << 20, Timeout: time.Minute}
	switch {
	case strings.HasPrefix(addr, "unix:"):
		s.Network, s.Address = "unix", strings.TrimPrefix(addr, "unix:")
	case strings.HasPrefix(addr, "/"):
		s.Network, s.Address = "unix", addr
	default:
		s.Network, s.Address = "tcp", strings.TrimPrefix(strings.TrimPrefix(addr, "tcp://"), "tcp:")
		if _, _, err := net.SplitHostPort(s.Address); err != nil {
			return nil, fmt.Errorf("QDT_CLAMD_ADDR: %w", err)
		}
	}
	if raw := os.Getenv("QDT_CLAMD_MAX_BYTES"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			return nil, errors.New("QDT_CLAMD_MAX_BYTES must be a positive byte count")
		}
		s.MaxBytes = n
	}
	if raw := os.Getenv("QDT_CLAMD_TIMEOUT"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return nil, errors.New("QDT_CLAMD_TIMEOUT must be a positive duration")
		}
		s.Timeout = d
	}
	return s, nil
}

// Configured reports whether files can be scanned at all.
func (s *Scanner) Configured() bool { return s != nil }

// Limit is the largest file the scanner accepts; 0 without a scanner.
func (s *Scanner) Limit() int64 {
	if s == nil {
		return 0
	}
	return s.MaxBytes
}

// Scan never fails: errors become Unscanned so callers decide what an unchecked file may do.
func (s *Scanner) Scan(ctx context.Context, data []byte) Result {
	if s == nil {
		return Result{Status: Unscanned, Signature: "Virenscanner nicht eingerichtet"}
	}
	if int64(len(data)) > s.MaxBytes {
		return Result{Status: TooLarge, Signature: "Datei größer als die Prüfgrenze"}
	}
	result, err := s.scan(ctx, data)
	if err != nil {
		return Result{Status: Unscanned, Signature: "Virenscanner nicht erreichbar"}
	}
	return result
}

func (s *Scanner) scan(ctx context.Context, data []byte) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, s.Network, s.Address)
	if err != nil {
		return Result{}, err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if _, err := conn.Write([]byte("zINSTREAM\x00")); err != nil {
		return Result{}, err
	}
	var size [4]byte
	for len(data) > 0 {
		n := min(len(data), chunkBytes)
		binary.BigEndian.PutUint32(size[:], uint32(n))
		if _, err := conn.Write(size[:]); err != nil {
			return Result{}, err
		}
		if _, err := conn.Write(data[:n]); err != nil {
			return Result{}, err
		}
		data = data[n:]
	}
	binary.BigEndian.PutUint32(size[:], 0)
	if _, err := conn.Write(size[:]); err != nil {
		return Result{}, err
	}
	reply := make([]byte, 0, 256)
	buf := make([]byte, 256)
	for len(reply) < 4096 && !bytes.ContainsRune(reply, 0) {
		n, err := conn.Read(buf)
		reply = append(reply, buf[:n]...)
		if err != nil {
			break
		}
	}
	return parseReply(string(reply))
}

func parseReply(reply string) (Result, error) {
	reply = strings.TrimSpace(strings.TrimRight(reply, "\x00\n"))
	reply = strings.TrimPrefix(reply, "stream: ")
	switch {
	case reply == "OK":
		return Result{Status: Clean}, nil
	case strings.HasSuffix(reply, " FOUND"):
		name := strings.TrimSpace(strings.TrimSuffix(reply, " FOUND"))
		if len(name) > 200 {
			name = name[:200]
		}
		return Result{Status: Infected, Signature: name}, nil
	case strings.Contains(reply, "size limit exceeded"):
		return Result{Status: TooLarge, Signature: "Datei größer als die Prüfgrenze des Scanners"}, nil
	default:
		return Result{}, fmt.Errorf("unexpected clamd reply")
	}
}
