package httpapi

import "testing"

func TestClientSiteCheckFlagsMerge(t *testing.T) {
	got := clientSiteCheckFlags{Warning: true}.merge(clientSiteCheckFlags{Error: true})
	if !got.Error || !got.Warning {
		t.Fatalf("%+v", got)
	}
}
