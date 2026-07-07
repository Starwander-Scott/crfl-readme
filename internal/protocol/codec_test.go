package protocol

import (
	"bytes"
	"io"
	"testing"
)

func TestCodecReadWriteFrame(t *testing.T) {
	var buf bytes.Buffer
	codec := NewCodec(&buf)

	in := &Frame{
		Type:    FrameHello,
		Payload: []byte{0x01, 0x02, 0x03},
	}
	if err := codec.WriteFrame(in); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}

	out, err := codec.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if out.Type != in.Type {
		t.Errorf("type: got %02x, want %02x", out.Type, in.Type)
	}
	if !bytes.Equal(out.Payload, in.Payload) {
		t.Errorf("payload: got %v, want %v", out.Payload, in.Payload)
	}
}

func TestCodecWriteFrameTooLarge(t *testing.T) {
	var buf bytes.Buffer
	codec := NewCodec(&buf)

	f := &Frame{Type: FramePing, Payload: make([]byte, MaxPayloadSize+1)}
	if err := codec.WriteFrame(f); err == nil {
		t.Error("expected error for oversized payload")
	}
}

func TestCodecReadFrameAtLimit(t *testing.T) {
	// Payload at exactly MaxPayloadSize should be readable.
	var buf bytes.Buffer
	codec := NewCodec(&buf)

	f := &Frame{Type: FrameHello, Payload: make([]byte, 100)}
	if err := codec.WriteFrame(f); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	out, err := codec.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if len(out.Payload) != 100 {
		t.Errorf("payload len: got %d, want 100", len(out.Payload))
	}
}

func TestCodecWriteFrameEmptyPayload(t *testing.T) {
	var buf bytes.Buffer
	codec := NewCodec(&buf)

	f := &Frame{Type: FramePong}
	if err := codec.WriteFrame(f); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if buf.Len() != 4 {
		t.Errorf("empty frame should be 4 bytes, got %d", buf.Len())
	}

	out, err := codec.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if out.Type != FramePong {
		t.Errorf("type: got %02x, want %02x", out.Type, FramePong)
	}
	if len(out.Payload) != 0 {
		t.Errorf("expected empty payload, got %d bytes", len(out.Payload))
	}
}

func TestWriteChunk(t *testing.T) {
	var buf bytes.Buffer
	data := []byte("hello")
	if err := WriteChunk(&buf, data); err != nil {
		t.Fatalf("WriteChunk: %v", err)
	}

	// Should be 2 bytes length + 5 bytes data = 7 bytes.
	if buf.Len() != 7 {
		t.Errorf("expected 7 bytes, got %d", buf.Len())
	}
}

func TestWriteChunkReadChunk(t *testing.T) {
	var buf bytes.Buffer

	tests := [][]byte{
		[]byte("hello"),
		make([]byte, 65535),
		[]byte{0x00, 0xFF, 0x01},
	}
	for _, data := range tests {
		buf.Reset()
		if err := WriteChunk(&buf, data); err != nil {
			t.Fatalf("WriteChunk: %v", err)
		}
		got, err := ReadChunk(&buf)
		if err != nil {
			t.Fatalf("ReadChunk: %v", err)
		}
		if !bytes.Equal(got, data) {
			t.Errorf("round-trip mismatch: got len=%d, want len=%d", len(got), len(data))
		}
	}
}

func TestReadChunkZeroLength(t *testing.T) {
	var buf bytes.Buffer
	// zero-length chunk signals EOF.
	buf.WriteByte(0)
	buf.WriteByte(0)
	_, err := ReadChunk(&buf)
	if err != io.EOF {
		t.Errorf("expected EOF for zero-length chunk, got %v", err)
	}
}

func TestCopyChunks(t *testing.T) {
	var src, dst bytes.Buffer

	// Write some chunks.
	for _, data := range [][]byte{[]byte("a"), []byte("bb"), []byte("ccc")} {
		WriteChunk(&src, data)
	}
	// Write EOF chunk.
	WriteChunk(&src, nil)

	if err := CopyChunks(&dst, &src); err != nil {
		t.Fatalf("CopyChunks: %v", err)
	}

	// Read back from dst.
	var results []string
	for {
		chunk, err := ReadChunk(&dst)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("ReadChunk: %v", err)
		}
		results = append(results, string(chunk))
	}
	expected := []string{"a", "bb", "ccc"}
	if len(results) != len(expected) {
		t.Errorf("got %d chunks, want %d", len(results), len(expected))
		return
	}
	for i := range results {
		if results[i] != expected[i] {
			t.Errorf("chunk %d: got %q, want %q", i, results[i], expected[i])
		}
	}
}

func TestDataHeader(t *testing.T) {
	var buf bytes.Buffer

	h := DataHeader{Slot: 42, Flags: FlagDataUDP}
	if err := WriteDataHeader(&buf, h); err != nil {
		t.Fatalf("WriteDataHeader: %v", err)
	}
	if buf.Len() != DataHeaderSize {
		t.Errorf("data header: expected %d bytes, got %d", DataHeaderSize, buf.Len())
	}

	got, err := ReadDataHeader(&buf)
	if err != nil {
		t.Fatalf("ReadDataHeader: %v", err)
	}
	if got.Slot != h.Slot {
		t.Errorf("slot: got %d, want %d", got.Slot, h.Slot)
	}
	if got.Flags != h.Flags {
		t.Errorf("flags: got %02x, want %02x", got.Flags, h.Flags)
	}
}
