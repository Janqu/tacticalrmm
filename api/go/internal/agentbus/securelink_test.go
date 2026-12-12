package agentbus

import "testing"

func TestSecureLink(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"nats://127.0.0.1:4222", true},
		{"nats://127.0.0.1:4222/", true},
		{"tls://127.0.0.1:4222", true},
		{"nats://[::1]:4222", true},
		{"nats://[::ffff:127.0.0.1]:4222", true},
		{"nats://localhost:4222", false},
		{"nats://10.0.0.5:4222", false},
		{"nats://nats.example:4222", false},
		{"nats://127.0.0.1:4222/,nats://evil:4222", false},
		{"nats://127.0.0.1:4222,nats://evil:4222", false},
		{"nats://127.0.0.1:4222 nats://evil:4222", false},
		{"nats://127.0.0.1:4222/path", false},
		{"nats://127.0.0.1:4222?x=1", false},
		{"nats://127.0.0.1:4222?", false},
		{"nats://127.0.0.1:4222#frag", false},
		{"nats://user:pass@127.0.0.1:4222", false},
		{"nats://user@127.0.0.1:4222", false},
		{"%zz", false},
	} {
		if got := (&Client{URL: tc.url}).SecureLink(); got != tc.want {
			t.Errorf("SecureLink(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
	var nilClient *Client
	if nilClient.SecureLink() {
		t.Error("nil client must not be a secure link")
	}
}
