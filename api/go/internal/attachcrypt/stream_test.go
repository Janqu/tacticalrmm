package attachcrypt

import (
	"bytes"
	"crypto/rand"
	"errors"
	"testing"
)

// streamObject seals plain part by part like a multipart upload.
func streamObject(t *testing.T, k *Keyring, plain, ctx []byte, partChunks int) ([]byte, string, []byte, []byte) {
	t.Helper()
	st, id, wrapped, header, err := k.NewStream(ctx, int64(len(plain)))
	if err != nil {
		t.Fatal(err)
	}
	obj := append([]byte{}, header...)
	part := partChunks * ChunkSize
	for off, n := 0, int64(0); off < len(plain); off, n = off+part, n+int64(partChunks) {
		end := min(off+part, len(plain))
		if obj, err = st.SealChunks(obj, n, plain[off:end]); err != nil {
			t.Fatal(err)
		}
	}
	if int64(len(obj)) != st.CipherSize() {
		t.Fatalf("cipher size %d, want %d", len(obj), st.CipherSize())
	}
	return obj, id, wrapped, header
}

func TestStreamMatchesSealFormat(t *testing.T) {
	k, _ := NewKeyring(key(t))
	ctx := []byte("videos/abc\x007")
	for _, size := range []int{1, ChunkSize - 1, ChunkSize, ChunkSize + 1, 3*ChunkSize + 17, 5 * ChunkSize} {
		plain := make([]byte, size)
		rand.Read(plain)
		obj, id, wrapped, _ := streamObject(t, k, plain, ctx, 2)
		got, err := open(k, obj, id, wrapped, ctx)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("size %d: Open of stream object failed: %v", size, err)
		}
		// And the other way round: a Seal object is readable chunk-wise.
		sealed, sid, swrapped := seal(t, k, plain, ctx)
		st, err := k.ResumeStream(sid, swrapped, sealed[:HeaderSize], ctx, int64(size))
		if err != nil {
			t.Fatal(err)
		}
		all, err := st.OpenChunks(nil, 0, sealed[HeaderSize:])
		if err != nil || !bytes.Equal(all, plain) {
			t.Fatalf("size %d: OpenChunks of sealed object failed: %v", size, err)
		}
	}
}

func TestStreamRangeAcrossChunkBoundaries(t *testing.T) {
	k, _ := NewKeyring(key(t))
	ctx := []byte("videos/r\x001")
	plain := make([]byte, 4*ChunkSize+999)
	rand.Read(plain)
	obj, id, wrapped, header := streamObject(t, k, plain, ctx, 3)
	st, err := k.ResumeStream(id, wrapped, header, ctx, int64(len(plain)))
	if err != nil {
		t.Fatal(err)
	}
	ranges := [][2]int64{{0, 0}, {0, ChunkSize - 1}, {ChunkSize - 1, ChunkSize}, {ChunkSize + 5, 3*ChunkSize + 2}, {4 * ChunkSize, int64(len(plain)) - 1}, {int64(len(plain)) - 1, int64(len(plain)) - 1}, {0, int64(len(plain)) - 1}}
	for _, r := range ranges {
		cs, ce, first, err := st.CipherRange(r[0], r[1])
		if err != nil {
			t.Fatal(err)
		}
		chunks, err := st.OpenChunks(nil, first, obj[cs:ce+1])
		if err != nil {
			t.Fatalf("range %v: %v", r, err)
		}
		off := r[0] - first*ChunkSize
		if got := chunks[off : off+r[1]-r[0]+1]; !bytes.Equal(got, plain[r[0]:r[1]+1]) {
			t.Fatalf("range %v: wrong plaintext", r)
		}
	}
	if _, _, _, err := st.CipherRange(0, int64(len(plain))); err == nil {
		t.Fatal("range past the end accepted")
	}
}

func TestStreamDetectsTampering(t *testing.T) {
	k, _ := NewKeyring(key(t))
	ctx := []byte("videos/t\x002")
	plain := make([]byte, 3*ChunkSize+10)
	rand.Read(plain)
	obj, id, wrapped, header := streamObject(t, k, plain, ctx, 1)
	st, _ := k.ResumeStream(id, wrapped, header, ctx, int64(len(plain)))
	cs, ce, first, _ := st.CipherRange(ChunkSize, 2*ChunkSize-1)
	flipped := bytes.Clone(obj[cs : ce+1])
	flipped[100] ^= 1
	if _, err := st.OpenChunks(nil, first, flipped); !errors.Is(err, ErrAuth) {
		t.Fatalf("flipped bit: %v", err)
	}
	// A chunk served at the wrong index (reordering) fails.
	if _, err := st.OpenChunks(nil, first+1, obj[cs:ce+1]); !errors.Is(err, ErrAuth) {
		t.Fatalf("reordered chunk: %v", err)
	}
	// The last chunk cannot be passed off as a middle one (truncation).
	cs, ce, first, _ = st.CipherRange(int64(len(plain))-1, int64(len(plain))-1)
	if _, err := st.OpenChunks(nil, first-1, obj[cs:ce+1]); !errors.Is(err, ErrAuth) {
		t.Fatalf("moved last chunk: %v", err)
	}
	// Another object's context, header or size fails.
	if _, err := k.ResumeStream(id, wrapped, header, []byte("videos/t\x003"), int64(len(plain))); !errors.Is(err, ErrAuth) {
		t.Fatalf("other context: %v", err)
	}
	other := bytes.Clone(header)
	other[10] ^= 1
	st2, err := k.ResumeStream(id, wrapped, other, ctx, int64(len(plain)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st2.OpenChunks(nil, 0, obj[HeaderSize:HeaderSize+ChunkSize+16]); !errors.Is(err, ErrAuth) {
		t.Fatalf("other header: %v", err)
	}
	st3, _ := k.ResumeStream(id, wrapped, header, ctx, int64(len(plain))+ChunkSize)
	cs, ce, first, _ = st.CipherRange(3*ChunkSize, 3*ChunkSize)
	if _, err := st3.OpenChunks(nil, first, obj[cs:ce+1]); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong size accepted: %v", err)
	}
	if _, err := st.SealChunks(nil, 0, plain[:10]); err == nil {
		t.Fatal("unaligned plaintext accepted")
	}
}

func TestMACIsPurposeBound(t *testing.T) {
	k, _ := NewKeyring(key(t))
	if bytes.Equal(k.MAC("a", []byte("x")), k.MAC("b", []byte("x"))) || !bytes.Equal(k.MAC("a", []byte("x")), k.MAC("a", []byte("x"))) {
		t.Fatal("MAC not purpose bound or not deterministic")
	}
}
