package agentbus

import (
	"context"
	"time"

	"github.com/ugorji/go/codec"
)

type IDSBlock struct {
	IP      string    `json:"ip"`
	Reason  string    `json:"reason"`
	Expires time.Time `json:"expires"`
	Active  bool      `json:"active"`
	Error   string    `json:"error,omitempty"`
}

// Decode only status fields intended for operators. Full reports include private rule-source configuration.
func (c *Client) IDSBlocks(ctx context.Context, id string) ([]IDSBlock, []string, error) {
	raw, err := c.requestBytes(ctx, id, map[string]any{"func": "ids_status"}, 5*time.Second)
	if err != nil {
		return nil, nil, err
	}
	var report struct {
		AgentID string     `json:"agent_id"`
		Blocked []IDSBlock `json:"blocked"`
		Managed []string   `json:"managed_allowlist"`
	}
	dec := codec.NewDecoderBytes(raw, messageHandle())
	if dec.Decode(&report) != nil || dec.NumBytesRead() != len(raw) || report.AgentID != id {
		return nil, nil, ErrInvalidReply
	}
	if report.Blocked == nil {
		report.Blocked = []IDSBlock{}
	}
	return report.Blocked, report.Managed, nil
}
