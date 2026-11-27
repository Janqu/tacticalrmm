package agentbus

import (
	"testing"
	"time"

	"github.com/ugorji/go/codec"
)

func TestSIEMLegacyWireTime(t *testing.T) {
	at := time.Date(2026, 11, 24, 14, 5, 23, 123456789, time.UTC)
	agentReply := SIEMBatch{
		AgentID: "agent-a", StreamID: "STREAM", NextAfter: 1,
		Events: []SIEMEvent{{
			Sequence: 1, Time: at, Kind: "ids_finding", Source: "ids",
			Finding: &SIEMFinding{Vector: "outbound_beacon", Process: "curl", DestinationPort: 443},
		}},
	}
	var encoded []byte
	if err := codec.NewEncoderBytes(&encoded, new(codec.MsgpackHandle)).Encode(agentReply); err != nil {
		t.Fatal(err)
	}
	batch, err := decodeSIEMBatch(encoded)
	if err != nil || batch.NextAfter != 1 || len(batch.Events) != 1 || !batch.Events[0].Time.Equal(at) ||
		batch.Events[0].Finding.Process != "curl" || batch.Events[0].Finding.DestinationPort != 443 {
		t.Fatalf("incompatible SIEM reply: %+v (%v)", batch, err)
	}
	if _, err := decodeSIEMBatch(append(encoded, 0)); err == nil {
		t.Fatal("accepted trailing reply data")
	}
}
