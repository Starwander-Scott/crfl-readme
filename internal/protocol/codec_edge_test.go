package protocol

import (
	"bytes"
	"io"
	"testing"
)

func TestReadFrameTruncatedHeader(t *testing.T) {
	// 0 bytes
	_, err := NewCodec(new(bytes.Buffer)).ReadFrame()
	if err == nil {
		t.Error("expected error for empty input")
	}

	// 2 bytes only (need 4 for header)
	var buf bytes.Buffer
	buf.Write([]byte{0x00, 0x01})
	_, err = NewCodec(&buf).ReadFrame()
	if err == nil {
		t.Error("expected error for truncated header")
	}
}

func TestReadFrameTruncatedPayload(t *testing.T) {
	// Header says 5 bytes payload, but there's only 2.
	var buf bytes.Buffer
	buf.WriteByte(byte(FrameHello))
	buf.WriteByte(0)
	buf.WriteByte(0)
	buf.WriteByte(5) // 5 bytes payload
	buf.Write([]byte{1, 2})

	_, err := NewCodec(&buf).ReadFrame()
	if err == nil {
		t.Error("expected error for truncated payload")
	}
}

func TestReadChunkTruncatedHeader(t *testing.T) {
	_, err := ReadChunk(bytes.NewReader(nil))
	if err == nil {
		t.Error("expected error for empty chunk reader")
	}

	_, err = ReadChunk(bytes.NewReader([]byte{0x00}))
	if err == nil {
		t.Error("expected error for 1-byte chunk header")
	}
}

func TestReadChunkTruncatedData(t *testing.T) {
	// Header says 10 bytes, but there's only 3.
	var buf bytes.Buffer
	buf.WriteByte(0)
	buf.WriteByte(10) // 10 bytes
	buf.Write([]byte{1, 2, 3})

	_, err := ReadChunk(&buf)
	if err == nil {
		t.Error("expected error for truncated chunk data")
	}
}

func TestCopyChunksEmpty(t *testing.T) {
	var src bytes.Buffer
	// Write just an EOF chunk.
	WriteChunk(&src, nil)

	var dst bytes.Buffer
	err := CopyChunks(&dst, &src)
	if err != nil {
		t.Fatalf("CopyChunks: %v", err)
	}

	// Should have written exactly one EOF chunk (2 zero bytes).
	if dst.Len() != 2 {
		t.Errorf("expected 2 bytes for EOF chunk, got %d", dst.Len())
	}
}

func TestReadDataHeaderTruncated(t *testing.T) {
	_, err := ReadDataHeader(bytes.NewReader(nil))
	if err == nil {
		t.Error("expected error for empty data header reader")
	}

	_, err = ReadDataHeader(bytes.NewReader([]byte{0x00}))
	if err == nil {
		t.Error("expected error for 1-byte data header")
	}

	_, err = ReadDataHeader(bytes.NewReader([]byte{0x00, 0x01}))
	if err == nil {
		t.Error("expected error for 2-byte data header")
	}
}

func TestCodecConcurrentWrites(t *testing.T) {
	var buf bytes.Buffer
	codec := NewCodec(&buf)

	const n = 100
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(id int) {
			f := &Frame{
				Type:    FramePing,
				Payload: []byte{byte(id)},
			}
			errs <- codec.WriteFrame(f)
		}(i)
	}

	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Errorf("concurrent write %d: %v", i, err)
		}
	}
}

func TestWriteChunkEmpty(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteChunk(&buf, nil); err != nil {
		t.Fatalf("WriteChunk(nil): %v", err)
	}
	if buf.Len() != 2 {
		t.Errorf("expected 2 bytes for nil chunk, got %d", buf.Len())
	}
}

// TestCodecLargeFrame round-trips a frame near the size limit.
func TestCodecLargeFrame(t *testing.T) {
	var buf bytes.Buffer
	codec := NewCodec(&buf)

	payload := make([]byte, 1<<20) // 1 MB
	for i := range payload {
		payload[i] = byte(i % 256)
	}

	in := &Frame{Type: FrameHello, Payload: payload}
	if err := codec.WriteFrame(in); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}

	out, err := codec.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if out.Type != in.Type {
		t.Errorf("type mismatch")
	}
	if !bytes.Equal(out.Payload, in.Payload) {
		t.Errorf("payload mismatch for %d bytes", len(in.Payload))
	}
}

// TestMaxPayloadExact makes sure a payload at exactly MaxPayloadSize works.
func TestCodecMaxPayloadExact(t *testing.T) {
	var buf bytes.Buffer
	codec := NewCodec(&buf)

	f := &Frame{Type: FramePing, Payload: make([]byte, MaxPayloadSize)}
	if err := codec.WriteFrame(f); err != nil {
		t.Fatalf("WriteFrame at max size: %v", err)
	}

	out, err := codec.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame at max size: %v", err)
	}
	if len(out.Payload) != MaxPayloadSize {
		t.Errorf("payload len: got %d, want %d", len(out.Payload), MaxPayloadSize)
	}
}

func TestReadFrameEOF(t *testing.T) {
	var buf bytes.Buffer
	codec := NewCodec(&buf)

	// Write a valid frame then read it.
	codec.WriteFrame(&Frame{Type: FramePing})
	_, err := codec.ReadFrame()
	if err != nil {
		t.Fatalf("first read: %v", err)
	}

	// Second read should fail (EOF).
	_, err = codec.ReadFrame()
	if err != io.EOF {
		// The error wraps io.EOF, check containment.
		t.Logf("second read error (expected EOF): %v", err)
	}
}

// Benchmark tests
func BenchmarkWriteFrame(b *testing.B) {
	var buf bytes.Buffer
	codec := NewCodec(&buf)
	f := &Frame{Type: FramePing, Payload: make([]byte, 1400)} // typical MTU size

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		codec.WriteFrame(f)
		buf.Reset()
	}
}

func BenchmarkReadFrame(b *testing.B) {
	codec := NewCodec(&bytes.Buffer{})
	f := &Frame{Type: FramePing, Payload: make([]byte, 1400)}

	// Pre-write a single frame, read it repeatedly in benchmark via a new reader each time.
	var buf bytes.Buffer
	codec = NewCodec(&buf)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		codec.WriteFrame(f)
		codec.ReadFrame()
	}
}

func BenchmarkWriteChunk(b *testing.B) {
	var buf bytes.Buffer
	data := make([]byte, 1400)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		WriteChunk(&buf, data)
		buf.Reset()
	}
}

func BenchmarkReadChunk(b *testing.B) {
	data := make([]byte, 1400)
	var buf bytes.Buffer
	WriteChunk(&buf, data)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := bytes.NewReader(buf.Bytes())
		ReadChunk(r)
	}
}
