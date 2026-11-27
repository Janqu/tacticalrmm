package httpapi

import (
	"context"
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Recent phone decisions for the owner's review list. Tool arguments are not
// kept, matching the approval record, which drops them once decided.
const mcpPhoneHistoryLimit = 50
const mcpPhoneHistoryTTL = 30 * 24 * time.Hour

type mcpPhoneHistoryEntry struct {
	Kind      string `json:"kind"`
	Reference string `json:"reference,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Client    string `json:"client,omitempty"`
	FlowID    string `json:"flow_id,omitempty"`
	Allowed   bool   `json:"allowed"`
	DecidedAt int64  `json:"decided_at"`
}

// recorded wraps a decision handler and logs successful decisions. It reads the
// request metadata first because deciding removes parts of it.
func (g *mcpPhoneGate) recorded(kind string, next fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		entry := mcpPhoneHistoryEntry{Kind: kind}
		if kind == "tool" {
			row, err := g.server.Login.Redis.HMGet(c.Context(), g.prefix()+"request:"+c.Params("id"), "tool", "client", "nonce").Result()
			if err == nil && len(row) == 3 {
				entry.Tool, _ = row[0].(string)
				entry.Client, _ = row[1].(string)
				if nonce, _ := row[2].(string); len(nonce) >= 12 {
					entry.Reference = nonce[:12]
				}
			}
		} else {
			entry.FlowID = c.Params("id")
		}
		if err := next(c); err != nil {
			return err
		}
		if status := c.Response().StatusCode(); status < 200 || status > 299 {
			return nil
		}
		var input struct {
			Allow *bool `json:"allow"`
			Trust bool  `json:"trust"`
		}
		if json.Unmarshal(c.Body(), &input) != nil || input.Allow == nil {
			return nil
		}
		if kind == "tool" && input.Trust {
			entry.Kind = "trust"
		}
		entry.Allowed, entry.DecidedAt = *input.Allow, time.Now().Unix()
		g.record(c.Context(), entry)
		return nil
	}
}

// record keeps one entry in the owner's review list. Kind "trust" opened a trust
// window; "trusted" is a call that passed through one without a review.
func (g *mcpPhoneGate) record(ctx context.Context, entry mcpPhoneHistoryEntry) {
	raw, _ := json.Marshal(entry)
	key := g.prefix() + "history"
	pipe := g.server.Login.Redis.TxPipeline()
	pipe.LPush(ctx, key, raw)
	pipe.LTrim(ctx, key, 0, mcpPhoneHistoryLimit-1)
	pipe.Expire(ctx, key, mcpPhoneHistoryTTL)
	if _, err := pipe.Exec(ctx); err != nil && g.server.Logger != nil {
		g.server.Logger.Warn("MCP phone history not recorded", "owner_id", g.owner)
	}
}

// history lists recent decisions to the paired phone only.
func (g *mcpPhoneGate) history(c fiber.Ctx) error {
	prefix := g.prefix()
	device, err := g.server.Login.Redis.Get(c.Context(), prefix+"device").Result()
	if err != nil || device != mcpOAuthHash(c.Cookies(mcpPhoneCookie)) {
		return fiber.ErrForbidden
	}
	rows, err := g.server.Login.Redis.LRange(c.Context(), prefix+"history", 0, mcpPhoneHistoryLimit-1).Result()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	out := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		if json.Valid([]byte(row)) {
			out = append(out, json.RawMessage(row))
		}
	}
	return c.JSON(fiber.Map{"history": out})
}
