package agentbus

import (
	"context"
	"strconv"
	"time"

	"github.com/ugorji/go/codec"
)

type SIEMFinding struct {
	Vector          string `json:"vector"`
	Severity        string `json:"severity"`
	Stage           string `json:"stage"`
	Direction       string `json:"direction"`
	SourceIP        string `json:"source_ip"`
	DestinationIP   string `json:"destination_ip"`
	SourcePort      int    `json:"source_port"`
	DestinationPort int    `json:"port"`
	Protocol        string `json:"protocol"`
	Process         string `json:"process"`
	Detail          string `json:"detail"`
}

type SIEMEvent struct {
	Sequence      int64        `json:"sequence"`
	Time          time.Time    `json:"time"`
	Source        string       `json:"source"`
	Kind          string       `json:"kind"`
	SourceIP      string       `json:"source_ip"`
	DestinationIP string       `json:"destination_ip"`
	EventID       int          `json:"event_id"`
	Finding       *SIEMFinding `json:"finding"`
}

type SIEMBatch struct {
	ExportDisabled bool        `json:"export_disabled"`
	AgentID        string      `json:"agent_id"`
	StreamID       string      `json:"stream_id"`
	DroppedThrough int64       `json:"dropped_through"`
	DroppedPending int64       `json:"dropped_pending"`
	NextAfter      int64       `json:"next_after"`
	More           bool        `json:"more"`
	Reset          bool        `json:"reset"`
	Events         []SIEMEvent `json:"events"`
}

func (c *Client) ReadSIEM(ctx context.Context, agent, stream string, after int64) (SIEMBatch, error) {
	request := map[string]any{"func": "siem_events", "payload": map[string]string{
		"stream_id": stream, "after": strconv.FormatInt(after, 10),
	}}
	reply, err := c.requestBytes(ctx, agent, request, 3*time.Second)
	if err != nil {
		return SIEMBatch{}, err
	}
	return decodeSIEMBatch(reply)
}

// Legacy SIEM timestamps use MessagePack raw bytes and require a typed destination.
func decodeSIEMBatch(reply []byte) (SIEMBatch, error) {
	var batch SIEMBatch
	decoder := codec.NewDecoderBytes(reply, messageHandle())
	if err := decoder.Decode(&batch); err != nil || decoder.NumBytesRead() != len(reply) {
		return SIEMBatch{}, ErrInvalidReply
	}
	return batch, nil
}
