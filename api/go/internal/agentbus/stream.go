package agentbus

import (
	"context"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

// Stream is one long-lived broker connection for interactive agent sessions
// (streamed command output, terminals). It closes when its context ends.
type Stream struct {
	nc   *nats.Conn
	stop func() bool
}

// Per-subscription pending bound: a slow WebSocket reader makes NATS drop
// messages (slow consumer) instead of growing memory without limit.
const streamPendingMsgs, streamPendingBytes = 1024, 8 << 20

func (c *Client) OpenStream(ctx context.Context) (*Stream, error) {
	if c == nil || strings.TrimSpace(c.URL) == "" {
		return nil, ErrUnavailable
	}
	nc, stop, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	return &Stream{nc: nc, stop: stop}, nil
}

func (s *Stream) Close() {
	s.stop()
	s.nc.Close()
}

// Publish sends once and waits for the broker flush; never retried.
func (s *Stream) Publish(ctx context.Context, subject string, payload map[string]any) error {
	if !literalSubject(subject) {
		return &PublishError{Err: ErrUnavailable}
	}
	var data []byte
	if err := codec.NewEncoderBytes(&data, messageHandle()).Encode(payload); err != nil {
		return &PublishError{Err: ErrUnavailable}
	}
	if err := s.nc.Publish(subject, data); err != nil {
		return &PublishError{Err: transportError(ctx, err), Ambiguous: true}
	}
	if err := s.nc.FlushWithContext(ctx); err != nil {
		return &PublishError{Err: transportError(ctx, err), Ambiguous: true}
	}
	return nil
}

// Subscribe delivers each message decoded by DecodeStream. Handlers run
// sequentially on one goroutine; blocking them is bounded by pending limits.
func (s *Stream) Subscribe(subject string, handle func(any)) error {
	if !literalSubject(subject) {
		return ErrUnavailable
	}
	sub, err := s.nc.Subscribe(subject, func(m *nats.Msg) { handle(DecodeStream(m.Data)) })
	if err != nil {
		return ErrUnavailable
	}
	if err := sub.SetPendingLimits(streamPendingMsgs, streamPendingBytes); err != nil {
		return ErrUnavailable
	}
	return s.nc.Flush()
}

// DecodeStream mirrors Python's lenient handling of streamed agent output:
// binary and invalid UTF-8 text decode with invalid bytes dropped
// (errors="ignore"), non-finite floats become nil, and undecodable data is
// returned as the raw text.
func DecodeStream(data []byte) any {
	var v any
	dec := codec.NewDecoderBytes(data, messageHandle())
	if len(data) == 0 || dec.Decode(&v) != nil || dec.NumBytesRead() != len(data) {
		return strings.ToValidUTF8(string(data), "")
	}
	return sanitizeStream(v)
}

func sanitizeStream(v any) any {
	switch x := v.(type) {
	case []byte:
		return strings.ToValidUTF8(string(x), "")
	case string:
		if utf8.ValidString(x) {
			return x
		}
		return strings.ToValidUTF8(x, "")
	case float32:
		return sanitizeStream(float64(x))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
		return x
	case []any:
		for i := range x {
			x[i] = sanitizeStream(x[i])
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[strings.ToValidUTF8(k, "")] = sanitizeStream(item)
		}
		return out
	case nil, bool, int64, uint64:
		return x
	default:
		return nil // MessagePack extensions have no JSON form.
	}
}
