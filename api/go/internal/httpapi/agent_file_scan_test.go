package httpapi

import (
	"bytes"
	"testing"
)

func TestUploadScanBuffer(t *testing.T) {
	s := &Server{Scanner: fakeClamd(t)}
	s.trackUploadScan("t1", "agent", "a.txt", 6)
	s.recordUploadChunk("t1", "other-agent", 0, []byte("xxx")) // ignored: wrong agent
	s.recordUploadChunk("t1", "agent", 0, []byte("abc"))
	s.recordUploadChunk("t1", "agent", 0, []byte("abc")) // retried chunk
	s.recordUploadChunk("t1", "agent", 3, []byte("def"))
	if scan := s.takeUploadScan("t1", "agent"); scan == nil || !bytes.Equal(scan.data, []byte("abcdef")) || scan.name != "a.txt" {
		t.Fatalf("complete upload not buffered: %+v", scan)
	}
	if s.takeUploadScan("t1", "agent") != nil {
		t.Fatal("buffer must be single use")
	}
	s.trackUploadScan("t2", "agent", "b.txt", 6)
	s.recordUploadChunk("t2", "agent", 3, []byte("def")) // gap: resumed or out of order
	if s.takeUploadScan("t2", "agent") != nil {
		t.Fatal("a transfer with gaps must stay unscanned")
	}
	s.trackUploadScan("big", "agent", "c.bin", s.Scanner.Limit()+1)
	if s.state().uploadScans["big"] != nil {
		t.Fatal("files over the scanner limit are not buffered")
	}
	for i := range fileScanMaxTracked + 2 {
		s.trackUploadScan(string(rune('a'+i)), "agent", "x", 1)
	}
	if len(s.state().uploadScans) != fileScanMaxTracked {
		t.Fatal("buffered uploads are not capped")
	}
	none := &Server{}
	none.trackUploadScan("t3", "agent", "d.txt", 1)
	if none.state().uploadScans["t3"] != nil {
		t.Fatal("no buffering without a scanner")
	}
}
