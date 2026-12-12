package agentbus

import "testing"

func TestSecureLink(t *testing.T) {
	for url, want := range map[string]bool{
		"nats://127.0.0.1:4222":    true,
		"nats://[::1]:4222":        true,
		"nats://localhost:4222":    true,
		"nats://10.0.0.5:4222":     false,
		"nats://nats.example:4222": false,
		"tls://127.0.0.1:4222":     true,
		"%zz":                      false,
	} {
		if got := (&Client{URL: url}).SecureLink(); got != want {
			t.Errorf("SecureLink(%q) = %v, want %v", url, got, want)
		}
	}
	var nilClient *Client
	if nilClient.SecureLink() {
		t.Error("nil client must not be a secure link")
	}
}
