package httpapi

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestFloorplanPreviewValidation(t *testing.T) {
	var valid bytes.Buffer
	if err := png.Encode(&valid, image.NewRGBA(image.Rect(0, 0, 400, 200))); err != nil {
		t.Fatal(err)
	}
	width, height, err := validateFloorplanPreview(valid.Bytes())
	if err != nil || width != 400 || height != 200 {
		t.Fatal(width, height, err)
	}
	for _, raw := range [][]byte{nil, []byte("<svg onload='alert(1)'/>"), []byte("%PDF-1.4"), valid.Bytes()[:30], bytes.Repeat([]byte("x"), inventoryAttachmentMax+1)} {
		if _, _, err := validateFloorplanPreview(raw); err == nil {
			t.Fatal("invalid or active background accepted")
		}
	}
	var tooWide bytes.Buffer
	if err := png.Encode(&tooWide, image.NewRGBA(image.Rect(0, 0, 8193, 1))); err != nil {
		t.Fatal(err)
	}
	if _, _, err := validateFloorplanPreview(tooWide.Bytes()); err == nil {
		t.Fatal("oversized image accepted")
	}
}
