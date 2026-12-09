package httpapi

import "testing"

func TestNetworkMapPeers(t *testing.T) {
	counts := map[socketPeer]int{}
	header := "sl local_address rem_address st\n"
	rows := "0: local 0100007F:01BB 01\n1: local 0100007F:01BB 01\n2: local 00000000:0000 0A\n3: local bad:01BB 01\n"
	if !readSocketPeers([]byte(header+rows), false, false, counts) || !readSocketPeers([]byte(header+"0: local 00000000000000000000000001000000:0016 01"), true, false, counts) {
		t.Fatal("valid tables rejected")
	}
	if len(counts) != 2 || counts[socketPeer{Address: "127.0.0.1", Port: 443}] != 2 || counts[socketPeer{Address: "::1", Port: 22}] != 1 {
		t.Fatal(counts)
	}
	if readSocketPeers(nil, false, false, counts) {
		t.Fatal("missing table accepted")
	}
}
