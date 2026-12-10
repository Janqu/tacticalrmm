package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ugorji/go/codec"
)

// Encodes like the agent (plain MsgpackHandle) and decodes like Svc.
func TestCleanMsgpackAgentTime(t *testing.T) {
	base := time.Date(2026, 12, 10, 11, 27, 12, 117000000, time.UTC)
	for _, at := range []time.Time{base, base.Truncate(time.Second), time.Date(2600, 1, 1, 0, 0, 0, 5, time.UTC)} {
		var raw []byte
		codec.NewEncoderBytes(&raw, new(codec.MsgpackHandle)).MustEncode(map[string]any{"capturing": false, "list": []any{map[string]any{"checked_at": at}}})
		var mh codec.MsgpackHandle
		mh.MapType = reflect.TypeOf(map[string]interface{}(nil))
		mh.RawToString = true
		var v any
		codec.NewDecoderBytes(raw, &mh).MustDecode(&v)
		b, err := json.Marshal(cleanMsgpack(v))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `\u0000`) {
			t.Fatalf("NUL left in %s", b)
		}
		var got struct {
			List []struct {
				CheckedAt string `json:"checked_at"`
			} `json:"list"`
		}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if at.Year() < 2200 {
			if parsed, err := time.Parse(time.RFC3339Nano, got.List[0].CheckedAt); err != nil || !parsed.Equal(at) {
				t.Fatalf("checked_at = %q, want %v", got.List[0].CheckedAt, at)
			}
		}
	}
	if got := cleanMsgpack("a\x00bc\xff"); got != "abc" {
		t.Fatalf("binary string = %q", got)
	}
	if got := cleanMsgpack("Grüße"); got != "Grüße" {
		t.Fatalf("text changed: %q", got)
	}
}
