package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	guacamoleMaxElementRunes = (64 << 10) - 1
	guacamoleMaxInstruction  = 256 << 10
	guacamoleMaxElements     = 256
	guacamoleHandshakeTTL    = 5 * time.Second
)

type rdpCredentials struct{ Username, Password, Domain string }

func writeGuacamoleInstruction(w io.Writer, elements []string) error {
	if len(elements) == 0 || len(elements) > guacamoleMaxElements {
		return errors.New("invalid guacamole instruction")
	}
	total := 0
	for i, element := range elements {
		length := utf8.RuneCountInString(element)
		total += len(element) + len(strconv.Itoa(length)) + 2
		if !utf8.ValidString(element) || length > guacamoleMaxElementRunes || total > guacamoleMaxInstruction {
			return errors.New("invalid guacamole element")
		}
		separator := ','
		if i == len(elements)-1 {
			separator = ';'
		}
		if _, err := fmt.Fprintf(w, "%d.%s%c", length, element, separator); err != nil {
			return err
		}
	}
	return nil
}

func readGuacamoleInstruction(r *bufio.Reader) ([]string, error) {
	elements := make([]string, 0, 16)
	total := 0
	for len(elements) < guacamoleMaxElements {
		var digits strings.Builder
		for {
			b, err := r.ReadByte()
			if err != nil {
				return nil, err
			}
			if b == '.' {
				break
			}
			if b < '0' || b > '9' || digits.Len() >= 5 {
				return nil, errors.New("invalid guacamole length")
			}
			digits.WriteByte(b)
		}
		length, err := strconv.Atoi(digits.String())
		if err != nil || length < 0 || length > guacamoleMaxElementRunes {
			return nil, errors.New("invalid guacamole length")
		}
		var value strings.Builder
		for range length {
			runeValue, _, err := r.ReadRune()
			if err != nil {
				return nil, err
			}
			value.WriteRune(runeValue)
			if value.Len() > guacamoleMaxElementRunes*utf8.UTFMax || total+value.Len() > guacamoleMaxInstruction {
				return nil, errors.New("guacamole instruction too large")
			}
		}
		separator, err := r.ReadByte()
		if err != nil || separator != ',' && separator != ';' {
			return nil, errors.New("invalid guacamole separator")
		}
		elements = append(elements, value.String())
		total += digits.Len() + value.Len() + 2
		if separator == ';' {
			return elements, nil
		}
	}
	return nil, errors.New("too many guacamole elements")
}

func guacdRDPHandshake(ctx context.Context, conn net.Conn, relayHost string, relayPort int, credentials rdpCredentials) (string, *bufio.Reader, error) {
	deadline := time.Now().Add(guacamoleHandshakeTTL)
	if value, ok := ctx.Deadline(); ok && value.Before(deadline) {
		deadline = value
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return "", nil, err
	}
	defer conn.SetDeadline(time.Time{})
	if err := writeGuacamoleInstruction(conn, []string{"select", "rdp"}); err != nil {
		return "", nil, err
	}
	reader := bufio.NewReader(conn)
	args, err := readGuacamoleInstruction(reader)
	if err != nil || len(args) == 0 || args[0] != "args" {
		return "", nil, errors.New("invalid guacd args")
	}
	values := map[string]string{
		"hostname": relayHost, "port": strconv.Itoa(relayPort),
		"username": credentials.Username, "password": credentials.Password, "domain": credentials.Domain,
		// The one-shot capability-bound relay authenticates the target; its ephemeral IP cannot match the endpoint certificate.
		"security": "nla", "ignore-cert": "true", "resize-method": "display-update",
	}
	if err := writeGuacamoleInstruction(conn, []string{"size", "1024", "768", "96"}); err != nil {
		return "", nil, err
	}
	for _, instruction := range [][]string{{"audio"}, {"video"}, {"image", "image/png", "image/jpeg"}, {"timezone", "UTC"}} {
		if err := writeGuacamoleInstruction(conn, instruction); err != nil {
			return "", nil, err
		}
	}
	connect := make([]string, len(args))
	connect[0] = "connect"
	for i, name := range args[1:] {
		connect[i+1] = values[name]
	}
	if err := writeGuacamoleInstruction(conn, connect); err != nil {
		return "", nil, err
	}
	ready, err := readGuacamoleInstruction(reader)
	if err != nil || len(ready) != 2 || ready[0] != "ready" || ready[1] == "" {
		return "", nil, errors.New("guacd did not become ready")
	}
	return ready[1], reader, nil
}

type oneShotListener struct {
	listener *net.TCPListener
	peers    map[string]struct{}
	used     bool
}

func newOneShotListener(bind string, peers []net.IP, timeout time.Duration) (*oneShotListener, error) {
	host, rawPort, _ := net.SplitHostPort(bind)
	port, _ := strconv.Atoi(rawPort)
	ip := net.ParseIP(host)
	if !ValidRemoteTunnelBind(bind) || timeout <= 0 || len(peers) == 0 {
		return nil, errors.New("invalid remote tunnel bind")
	}
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: ip, Port: port})
	if err != nil {
		return nil, err
	}
	if err := listener.SetDeadline(time.Now().Add(timeout)); err != nil {
		listener.Close()
		return nil, err
	}
	allowed := make(map[string]struct{}, len(peers))
	for _, peer := range peers {
		if peer != nil {
			allowed[peer.String()] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		listener.Close()
		return nil, errors.New("invalid remote tunnel peer")
	}
	return &oneShotListener{listener: listener, peers: allowed}, nil
}

func (l *oneShotListener) Addr() net.Addr { return l.listener.Addr() }
func (l *oneShotListener) Close() error   { return l.listener.Close() }

func (l *oneShotListener) AcceptOne() (net.Conn, error) {
	if l.used {
		return nil, errors.New("remote tunnel listener already used")
	}
	l.used = true
	defer l.listener.Close()
	conn, err := l.listener.AcceptTCP()
	if err != nil {
		return nil, err
	}
	peer, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok {
		conn.Close()
		return nil, errors.New("invalid remote tunnel peer")
	}
	if _, ok := l.peers[peer.IP.String()]; !ok {
		conn.Close()
		return nil, errors.New("remote tunnel peer rejected")
	}
	return conn, nil
}

type guacdDial func(context.Context, string, string) (net.Conn, error)

// GuacdConnector contains only the internal daemon address. Session credentials
// belong to a claimed in-memory ticket and must never be added here.
type GuacdConnector struct {
	address string
	dial    guacdDial
}

func NewGuacdConnector(address string) (*GuacdConnector, error) {
	host, rawPort, err := net.SplitHostPort(address)
	port, portErr := strconv.Atoi(rawPort)
	if err != nil || portErr != nil || host == "" || port < 1 || port > 65535 || strings.ContainsAny(host, "@/\\?# \t\r\n") {
		return nil, errors.New("invalid guacd address")
	}
	dialer := &net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}
	return &GuacdConnector{address: address, dial: dialer.DialContext}, nil
}

func (g *GuacdConnector) Address() string {
	if g == nil {
		return ""
	}
	return g.address
}

func (g *GuacdConnector) Health(ctx context.Context) error {
	if g == nil || g.dial == nil {
		return errors.New("guacd is disabled")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}
	conn, err := g.dial(ctx, "tcp", g.address)
	if err != nil {
		return err
	}
	return conn.Close()
}

func (g *GuacdConnector) Dial(ctx context.Context) (net.Conn, error) {
	if g == nil || g.dial == nil {
		return nil, errors.New("guacd is disabled")
	}
	return g.dial(ctx, "tcp", g.address)
}

func ValidRemoteTunnelBind(bind string) bool {
	host, rawPort, err := net.SplitHostPort(bind)
	port, portErr := strconv.Atoi(rawPort)
	ip := net.ParseIP(host)
	return err == nil && portErr == nil && port >= 0 && port <= 65535 && ip != nil && !ip.IsUnspecified() && (ip.IsLoopback() || ip.IsPrivate())
}
