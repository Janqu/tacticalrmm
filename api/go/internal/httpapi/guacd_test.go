package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNewGuacdConnectorIsFailClosed(t *testing.T) {
	for _, address := range []string{"", "guacd", "http://guacd:4822", "guacd:0", "guacd:70000", "user@guacd:4822"} {
		if _, err := NewGuacdConnector(address); err == nil {
			t.Fatalf("accepted unsafe guacd address %q", address)
		}
	}
	if connector, err := NewGuacdConnector("guacd:4822"); err != nil || connector.Address() != "guacd:4822" {
		t.Fatalf("valid address rejected: %#v %v", connector, err)
	}
}

func TestGuacamoleCodecRoundTripAndLimits(t *testing.T) {
	var wire strings.Builder
	if err := writeGuacamoleInstruction(&wire, []string{"select", "rdp", "ü"}); err != nil {
		t.Fatal(err)
	}
	got, err := readGuacamoleInstruction(bufio.NewReader(strings.NewReader(wire.String())))
	if err != nil || !reflect.DeepEqual(got, []string{"select", "rdp", "ü"}) {
		t.Fatalf("round trip %#v %v wire=%q", got, err, wire.String())
	}
	for _, invalid := range []string{"x.bad;", "1.a,;", "65537." + strings.Repeat("a", 65537) + ";", "3.ab;"} {
		if _, err := readGuacamoleInstruction(bufio.NewReader(strings.NewReader(invalid))); err == nil {
			t.Fatalf("accepted invalid instruction prefix %.20q", invalid)
		}
	}
}

func TestGuacdRDPHandshakeUsesOnlyFixedTargetAndTicketCredentials(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		r := bufio.NewReader(server)
		selectInstruction, err := readGuacamoleInstruction(r)
		if err != nil || !reflect.DeepEqual(selectInstruction, []string{"select", "rdp"}) {
			done <- fmt.Errorf("select %#v: %w", selectInstruction, err)
			return
		}
		args := []string{"args", "hostname", "port", "username", "password", "domain", "security", "ignore-cert", "resize-method"}
		if err := writeGuacamoleInstruction(server, args); err != nil {
			done <- err
			return
		}
		for range 5 {
			if _, err := readGuacamoleInstruction(r); err != nil {
				done <- err
				return
			}
		}
		connect, err := readGuacamoleInstruction(r)
		want := []string{"connect", "10.0.0.8", "43123", "alice", "secret", "ACME", "nla", "true", "display-update"}
		if err != nil || !reflect.DeepEqual(connect, want) {
			done <- fmt.Errorf("connect %#v want %#v: %w", connect, want, err)
			return
		}
		done <- writeGuacamoleInstruction(server, []string{"ready", "connection-id"})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if id, _, err := guacdRDPHandshake(ctx, client, "10.0.0.8", 43123, rdpCredentials{Username: "alice", Password: "secret", Domain: "ACME"}); err != nil || id != "connection-id" {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestOneShotListenerRequiresScopedPeerAndDeadline(t *testing.T) {
	if _, err := newOneShotListener("0.0.0.0:0", []net.IP{net.ParseIP("127.0.0.1")}, time.Second); err == nil {
		t.Fatal("accepted unspecified bind")
	}
	listener, err := newOneShotListener("127.0.0.1:0", []net.IP{net.ParseIP("127.0.0.1")}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	accepted, err := listener.AcceptOne()
	if err != nil {
		t.Fatal(err)
	}
	accepted.Close()
	if _, err := listener.AcceptOne(); err == nil {
		t.Fatal("listener accepted twice")
	}
}

func TestRemoteTunnelBindMustBeExplicitPrivateIP(t *testing.T) {
	for _, bind := range []string{"", ":0", "0.0.0.0:0", "[::]:0", "localhost:0", "8.8.8.8:443", "127.0.0.1:-1"} {
		if ValidRemoteTunnelBind(bind) {
			t.Fatalf("accepted unsafe bind %q", bind)
		}
	}
	for _, bind := range []string{"127.0.0.1:0", "[::1]:0", "10.0.0.8:43123"} {
		if !ValidRemoteTunnelBind(bind) {
			t.Fatalf("rejected safe bind %q", bind)
		}
	}
}

func TestRDPCredentialsStayInOneShotMemoryTicket(t *testing.T) {
	s := &Server{}
	want := rdpCredentials{Username: "alice", Password: "secret", Domain: "ACME"}
	ticket, ok := s.newRemoteProxyTicketWithCredentials("agent", "host", 7, "operator", "digest", "rdp", 3389, want, time.Now())
	if !ok {
		t.Fatal("ticket rejected")
	}
	claimed, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent", remoteSessionKindProxy, time.Now())
	if !ok || claimed.RDPCredentials != want {
		t.Fatal("credentials lost before claim")
	}
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent", remoteSessionKindProxy, time.Now()); ok {
		t.Fatal("credential ticket reused")
	}
	encoded := fmt.Sprintf("%#v", map[string]any{"session_id": ticket.ID, "protocol": ticket.Protocol, "port": ticket.Port, "expires_at": ticket.ExpiresAt})
	if strings.Contains(encoded, "alice") || strings.Contains(encoded, "secret") || strings.Contains(encoded, "ACME") {
		t.Fatal("credentials entered response shape")
	}
}

func TestExpiredRDPCredentialsAreEvictedWithoutAnotherRequest(t *testing.T) {
	s := &Server{}
	ticket := remoteSessionTicket{ID: "expired-secret", Kind: remoteSessionKindProxy, ExpiresAt: time.Now().Add(10 * time.Millisecond), RDPCredentials: rdpCredentials{Password: "secret"}}
	if _, ok := s.storeRemoteSessionTicket(ticket, time.Now()); !ok {
		t.Fatal("ticket rejected")
	}
	time.Sleep(30 * time.Millisecond)
	state := s.state()
	state.remoteMu.Lock()
	_, exists := state.remote[ticket.ID]
	state.remoteMu.Unlock()
	if exists {
		t.Fatal("expired credential ticket retained")
	}
}

func TestRDPClientOpcodeAllowlist(t *testing.T) {
	for _, opcode := range []string{"", "sync", "mouse", "key", "size", "disconnect"} {
		if !rdpClientOpcodeAllowed(opcode) {
			t.Fatalf("required opcode %q rejected", opcode)
		}
	}
	for _, opcode := range []string{"select", "connect", "clipboard", "file", "pipe", "audio", "blob", "end"} {
		if rdpClientOpcodeAllowed(opcode) {
			t.Fatalf("unsafe opcode %q accepted", opcode)
		}
	}
}

func TestRDPClientInstructionBounds(t *testing.T) {
	valid := [][]string{{"sync", "1"}, {"mouse", "7680", "4320", "31"}, {"key", "4294967295", "1"}, {"size", "1920", "1080"}, {"disconnect"}}
	for _, instruction := range valid {
		if !validRDPClientInstruction(instruction) {
			t.Fatalf("valid instruction rejected: %#v", instruction)
		}
	}
	invalid := [][]string{{"size", "0", "1080"}, {"size", "7681", "1080"}, {"mouse", "1", "2", "32"}, {"key", "1", "2"}, {"sync", "-1"}, {"disconnect", "extra"}, {"clipboard", "text/plain"}}
	for _, instruction := range invalid {
		if validRDPClientInstruction(instruction) {
			t.Fatalf("invalid instruction accepted: %#v", instruction)
		}
	}
}

func TestRemoteProxyActiveSessionsAreBoundedAndReleased(t *testing.T) {
	s := &Server{}
	ticket := remoteSessionTicket{UserID: 7, AgentID: "agent"}
	for i := 0; i < 4; i++ {
		if !s.reserveRemoteProxy(ticket) {
			t.Fatalf("session %d rejected", i)
		}
	}
	if s.reserveRemoteProxy(ticket) {
		t.Fatal("fifth active session accepted")
	}
	s.releaseRemoteProxy(ticket)
	if !s.reserveRemoteProxy(ticket) {
		t.Fatal("released capacity was not reusable")
	}
}

func TestRDPCredentialValidation(t *testing.T) {
	for _, value := range []string{"", "a\x00b", "a\nb", strings.Repeat("x", 257), "\xff"} {
		if validRDPCredential(value, 256, true) {
			t.Fatalf("accepted invalid credential %q", value)
		}
	}
	if !validRDPCredential("Jörg", 256, true) || !validRDPCredential("", 256, false) {
		t.Fatal("valid credential rejected")
	}
}

func TestGuacdHealthUsesBoundedConnectorSeam(t *testing.T) {
	want := errors.New("unavailable")
	connector, err := NewGuacdConnector("guacd:4822")
	if err != nil {
		t.Fatal(err)
	}
	connector.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "guacd:4822" {
			t.Fatalf("unexpected dial %s %s", network, address)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("health dial has no deadline")
		}
		return nil, want
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := connector.Health(ctx); !errors.Is(err, want) {
		t.Fatalf("health error %v", err)
	}
}
