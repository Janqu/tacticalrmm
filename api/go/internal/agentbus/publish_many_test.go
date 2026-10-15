package agentbus

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPublishManyOneFlush(t *testing.T) {
	url, requests := fakePeer(t, "publish", nil)
	done := make(chan error, 1)
	go func() {
		done <- (&Client{URL: url}).PublishMany(context.Background(), []Message{
			{"agent-a", map[string]any{"func": "rawcmd", "id": int64(1)}},
			{"agent-b", map[string]any{"func": "rawcmd", "id": int64(2)}},
		}, time.Second)
	}()
	var ids []any
	for range 2 {
		select {
		case payload := <-requests:
			ids = append(ids, payload["id"])
		case <-time.After(time.Second):
			t.Fatal("publication missing")
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if ids[0] != int64(1) || ids[1] != int64(2) || len(requests) != 0 {
		t.Fatalf("order or duplicates %v", ids)
	}
}

func TestPublishManyFailures(t *testing.T) {
	var failure *PublishError
	// An invalid subject anywhere rejects the batch before connecting.
	err := (&Client{URL: "nats://127.0.0.1:1"}).PublishMany(context.Background(), []Message{{"ok", nil}, {"bad subject", nil}}, time.Second)
	if !errors.As(err, &failure) || failure.Ambiguous || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("invalid subject %v", err)
	}
	if err := (&Client{URL: "nats://127.0.0.1:1"}).PublishMany(context.Background(), nil, time.Second); err != nil {
		t.Fatal("empty batch must not connect", err)
	}
	err = (&Client{URL: "nats://127.0.0.1:1"}).PublishMany(context.Background(), []Message{{"agent", nil}}, time.Second)
	if !errors.As(err, &failure) || failure.Ambiguous {
		t.Fatalf("connect failure must be known-unsent %v", err)
	}
	url, requests := fakePeer(t, "publish-disconnect", nil)
	err = (&Client{URL: url}).PublishMany(context.Background(), []Message{{"agent", map[string]any{"func": "x"}}}, 200*time.Millisecond)
	if !errors.As(err, &failure) || !failure.Ambiguous {
		t.Fatalf("disconnect after publish must be ambiguous %v", err)
	}
	<-requests
}
