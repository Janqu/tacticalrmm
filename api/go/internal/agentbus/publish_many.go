package agentbus

import (
	"context"
	"strings"
	"time"

	"github.com/ugorji/go/codec"
)

// Message is one fire-and-forget agent command for PublishMany.
type Message struct {
	Subject string
	Payload map[string]any
}

// PublishMany mirrors Django's abulk_nats_command: one connection, every
// message published once, then a single flush. Every message is validated and
// encoded before connecting, so a non-ambiguous error means nothing was sent.
// Any failure after the first publish is ambiguous for the whole batch and
// must never be retried automatically.
func (c *Client) PublishMany(ctx context.Context, messages []Message, timeout time.Duration) error {
	if ctx.Err() != nil {
		return &PublishError{Err: transportError(ctx, ctx.Err())}
	}
	if c == nil || strings.TrimSpace(c.URL) == "" {
		return &PublishError{Err: ErrUnavailable}
	}
	if timeout <= 0 {
		return &PublishError{Err: ErrTimeout}
	}
	encoded := make([][]byte, len(messages))
	for i, message := range messages {
		if !literalSubject(message.Subject) {
			return &PublishError{Err: ErrUnavailable}
		}
		if err := codec.NewEncoderBytes(&encoded[i], messageHandle()).Encode(message.Payload); err != nil {
			return &PublishError{Err: ErrUnavailable}
		}
	}
	if len(messages) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	nc, stop, err := c.connect(ctx)
	if err != nil {
		return &PublishError{Err: err}
	}
	defer stop()
	defer nc.Close()
	if ctx.Err() != nil {
		return &PublishError{Err: transportError(ctx, ctx.Err())}
	}
	for i, message := range messages {
		if err := nc.Publish(message.Subject, encoded[i]); err != nil {
			return &PublishError{Err: transportError(ctx, err), Ambiguous: true}
		}
	}
	if err := nc.FlushWithContext(ctx); err != nil {
		return &PublishError{Err: transportError(ctx, err), Ambiguous: true}
	}
	if err := nc.LastError(); err != nil {
		return &PublishError{Err: transportError(ctx, err), Ambiguous: true}
	}
	return nil
}
