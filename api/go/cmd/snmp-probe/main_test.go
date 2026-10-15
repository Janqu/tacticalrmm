package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
)

func TestSiteBatchesAndFailure(t *testing.T) {
	for _, failure := range []string{"success", "http-failure", "invalid-ack", "wrong-count"} {
		t.Run(failure, func(t *testing.T) {
			var posts atomic.Int32
			seen := map[int64]bool{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-API-KEY") != "site-only" {
					t.Error("missing dedicated key")
				}
				if r.Method == "GET" {
					devices := make([]device, 51)
					for i := range devices {
						devices[i] = device{ID: int64(i + 1), IP: "192.0.2.1", Port: 161, Community: "private"}
					}
					json.NewEncoder(w).Encode(devices)
					return
				}
				posts.Add(1)
				if failure == "http-failure" {
					w.WriteHeader(503)
					w.Write([]byte("private-community-and-key"))
					return
				}
				var rows []reading
				if json.NewDecoder(r.Body).Decode(&rows) != nil || len(rows) > 25 {
					t.Error("invalid readings batch")
				}
				for _, row := range rows {
					if seen[row.ID] {
						t.Error("duplicate reading")
					}
					seen[row.ID] = true
				}
				switch failure {
				case "invalid-ack":
					w.Write([]byte("private-response-not-json"))
				case "wrong-count":
					w.Write([]byte(`{"devices":0}`))
				default:
					json.NewEncoder(w).Encode(map[string]int{"devices": len(rows)})
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var out bytes.Buffer
			err := pollSite(ctx, server.Client(), server.URL, "site-only", func(ctx context.Context, d device) reading {
				return reading{ID: d.ID, Reachable: true, Metrics: map[string]any{"value": 1}}
			}, &out)
			if failure != "success" {
				if err == nil || posts.Load() != 1 || strings.Contains(err.Error(), "private-") {
					t.Fatalf("failed POST retried or leaked: %v", err)
				}
			} else if err != nil || posts.Load() != 3 || len(seen) != 51 {
				t.Fatalf("bad batching: %v %d %d", err, posts.Load(), len(seen))
			}
		})
	}
}

func TestRejectInvalidDeviceListBeforePolling(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `[{"id":1,"ip":"0.0.0.0","port":161,"community":"private"}]`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
		err := pollSite(context.Background(), server.Client(), server.URL, "key", func(context.Context, device) reading { t.Error("polled invalid device list"); return reading{} }, &bytes.Buffer{})
		server.Close()
		if err == nil {
			t.Fatal("invalid list accepted")
		}
	}
}

func TestEndpointAndRedirectSafety(t *testing.T) {
	for _, base := range []string{"http://example.test", "https://user:secret@example.test", "https://example.test/path", "https://example.test/?secret=x"} {
		if _, err := probeEndpoint(base, "agent-1"); err == nil {
			t.Fatal("unsafe origin accepted")
		}
	}
	if _, err := probeEndpoint("https://example.test", "../another-site"); err == nil {
		t.Fatal("path traversal accepted")
	}
	var redirected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			redirected.Add(1)
		}
		w.Header().Set("Location", "/redirected")
		w.WriteHeader(302)
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	_, err := apiRequest(context.Background(), client, server.URL, "private", nil)
	if err == nil || redirected.Load() != 0 {
		t.Fatal("credential-bearing redirect followed")
	}
}

// Exercise the actual GoSNMP wire transport against a loopback-only fake device.
func TestLoopbackSNMP(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	done := make(chan error, 1)
	go func() {
		buffer := make([]byte, 65535)
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, addr, err := conn.ReadFrom(buffer)
		if err != nil {
			done <- err
			return
		}
		codec := &gosnmp.GoSNMP{}
		packet, err := codec.SnmpDecodePacket(buffer[:n])
		if err != nil {
			done <- err
			return
		}
		packet.PDUType = gosnmp.GetResponse
		packet.Variables = []gosnmp.SnmpPDU{{Name: sysDescr, Type: gosnmp.OctetString, Value: []byte("Synthetic switch")}, {Name: sysUptime, Type: gosnmp.TimeTicks, Value: uint32(900)}}
		encoded, err := packet.MarshalMsg()
		if err == nil {
			_, err = conn.WriteTo(encoded, addr)
		}
		done <- err
	}()
	r := pollNetwork(context.Background(), device{ID: 1, IP: "127.0.0.1", Port: uint16(conn.LocalAddr().(*net.UDPAddr).Port), Community: "synthetic", Kind: "other"}, time.Second, 0)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !r.Reachable || r.Model == nil || *r.Model != "Synthetic switch" || r.Metrics["uptime.seconds"] != 9.0 {
		t.Fatalf("wire transport failed: %+v", r)
	}
}
