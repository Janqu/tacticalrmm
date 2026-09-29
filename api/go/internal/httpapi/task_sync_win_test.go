package httpapi

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
)

func TestWindowsTaskSyncRequiresNATSBeforeClaim(t *testing.T) {
	for _, bus := range []*agentbus.Client{nil, {URL: "  "}} {
		server := &Server{NATS: bus} // No DB: a missing transport must not even claim.
		if _, err := server.SyncWindowsTasks(context.Background(), time.Now(), false); !errors.Is(err, agentbus.ErrUnavailable) {
			t.Fatalf("unconfigured NATS: %v", err)
		}
	}
}
