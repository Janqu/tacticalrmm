package httpapi

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestServicePasswordExchangeSingleUse(t *testing.T) {
	var exchange servicePasswordExchange
	key := servicePasswordKey{ticket: 1, requester: 2, assignee: 3, site: 4, client: 5}
	if err := exchange.put(key, []byte("example only")); err != nil {
		t.Fatal(err)
	}
	if err := exchange.put(key, []byte("replacement")); err == nil {
		t.Fatal("pending handoff was replaced")
	}
	other := key
	other.requester++
	if _, ok := exchange.take(other); ok {
		t.Fatal("another contact retrieved the password")
	}
	other = key
	other.fromPortal = true
	if _, ok := exchange.take(other); ok {
		t.Fatal("the reverse direction retrieved the password")
	}

	var consumers sync.WaitGroup
	var successes atomic.Int32
	for range 20 {
		consumers.Go(func() {
			if password, ok := exchange.take(key); ok {
				successes.Add(1)
				if password != "example only" {
					t.Error("unexpected password")
				}
			}
		})
	}
	consumers.Wait()
	if got := successes.Load(); got != 1 {
		t.Fatalf("%d successful consumers, want 1", got)
	}
}

func TestServicePasswordExchangeExpiryAndRevocation(t *testing.T) {
	var exchange servicePasswordExchange
	key := servicePasswordKey{ticket: 1}
	if err := exchange.put(key, []byte("expired")); err != nil {
		t.Fatal(err)
	}
	exchange.mu.Lock()
	exchange.entries[key].expires = time.Now().Add(-time.Second)
	exchange.mu.Unlock()
	if _, ok := exchange.take(key); ok {
		t.Fatal("expired password was retrieved")
	}
	if err := exchange.put(key, []byte("revoked")); err != nil {
		t.Fatal(err)
	}
	exchange.mu.Lock()
	exchange.remove(key)
	exchange.mu.Unlock()
	if _, ok := exchange.take(key); ok {
		t.Fatal("revoked password was retrieved")
	}
}
