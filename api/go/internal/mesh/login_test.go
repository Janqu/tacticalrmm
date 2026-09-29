package mesh

import (
	"strings"
	"testing"
)

func TestLoginToken(t *testing.T) {
	token, err := LoginToken("user//Admin", strings.Repeat("01", 80))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := meshBase64.DecodeString(token); err != nil {
		t.Fatal(err)
	}
	if len(token) < 100 {
		t.Fatalf("token too short: %d", len(token))
	}
}
