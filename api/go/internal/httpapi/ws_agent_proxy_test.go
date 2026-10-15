package httpapi

import "testing"

func TestProxySequenceAcceptsOnlyPositiveIntegers(t *testing.T) {
	for _, value := range []any{nil, "1", float64(1), int64(0), int64(-1), uint64(0)} {
		if _, ok := proxySequence(value); ok {
			t.Fatalf("accepted invalid sequence %#v", value)
		}
	}
	for _, value := range []any{int64(1), uint64(2)} {
		if _, ok := proxySequence(value); !ok {
			t.Fatalf("rejected sequence %#v", value)
		}
	}
}
