package httpapi

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
)

func TestAgentScreenshotReply(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var file bytes.Buffer
	if err := jpeg.Encode(&file, img, nil); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(file.Bytes())
	for _, reply := range []any{map[string]any{"retcode": int64(0), "stdout": encoded}, map[string]any{"retcode": uint64(0), "stdout": encoded}} {
		got, err := agentScreenshotReply(reply)
		if err != nil || got != encoded {
			t.Fatalf("valid image rejected: %v", err)
		}
	}
	for _, reply := range []any{nil, map[string]any{"retcode": int64(1), "stdout": encoded},
		map[string]any{"retcode": int64(0), "stdout": "not-base64"},
		map[string]any{"retcode": int64(0), "stdout": base64.StdEncoding.EncodeToString([]byte("not-jpeg"))},
		map[string]any{"retcode": int64(0), "stdout": strings.Repeat("A", base64.StdEncoding.EncodedLen(500000)+4)},
	} {
		if _, err := agentScreenshotReply(reply); err == nil {
			t.Fatalf("invalid reply accepted: %#v", reply)
		}
	}
}
