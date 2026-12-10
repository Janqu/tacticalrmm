package api

import (
	"encoding/binary"
	"strings"
	"time"
	"unicode/utf8"
)

// cleanMsgpack makes decoded agent data storable as jsonb. Agents encode
// time.Time without WriteExt, so a timestamp arrives as the raw 4, 8 or 12
// byte msgpack timestamp; RawToString turns it into a string with NUL bytes
// that Postgres rejects. Such strings become RFC 3339 times, any other
// binary string loses its NUL bytes and invalid UTF-8.
func cleanMsgpack(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, item := range x {
			x[k] = cleanMsgpack(item)
		}
	case []any:
		for i, item := range x {
			x[i] = cleanMsgpack(item)
		}
	case string:
		if utf8.ValidString(x) && !strings.ContainsRune(x, 0) {
			return x
		}
		if t, ok := msgpackTime([]byte(x)); ok {
			return t.UTC().Format(time.RFC3339Nano)
		}
		return strings.ToValidUTF8(strings.ReplaceAll(x, "\x00", ""), "")
	}
	return v
}

// msgpackTime decodes the msgpack timestamp extension payload.
func msgpackTime(b []byte) (time.Time, bool) {
	var t time.Time
	switch len(b) {
	case 4:
		t = time.Unix(int64(binary.BigEndian.Uint32(b)), 0)
	case 8:
		n := binary.BigEndian.Uint64(b)
		t = time.Unix(int64(n&0x3ffffffff), int64(n>>34))
	case 12:
		t = time.Unix(int64(binary.BigEndian.Uint64(b[4:])), int64(binary.BigEndian.Uint32(b)))
	default:
		return t, false
	}
	return t, t.Year() >= 2000 && t.Year() < 2200
}
