package protocol

import (
	"encoding/binary"
	"fmt"
	"io"
	"sync"
)

const (
	// MaxPayloadSize is the largest allowed frame payload (16 MB - 1 byte).
	// Limited by 3-byte header field (max 2^24 - 1).
	MaxPayloadSize = (1 << 24) - 1
	// headerSize: 1 byte type + 3 bytes big-endian payload length.
	headerSize = 4
)

// Codec reads and writes length-prefixed binary frames over a stream.
// It is safe for concurrent writes.
type Codec struct {
	rw      io.ReadWriter
	writeMu sync.Mutex
}

func NewCodec(rw io.ReadWriter) *Codec {
	return &Codec{rw: rw}
}

// ReadFrame blocks until a complete frame is read.
func (c *Codec) ReadFrame() (*Frame, error) {
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(c.rw, header); err != nil {
		return nil, fmt.Errorf("read frame header: %w", err)
	}

	ft := FrameType(header[0])
	payloadLen := uint32(header[1])<<16 | uint32(header[2])<<8 | uint32(header[3])

	if payloadLen > MaxPayloadSize {
		return nil, fmt.Errorf("frame payload too large: %d > %d", payloadLen, MaxPayloadSize)
	}

	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if _, err := io.ReadFull(c.rw, payload); err != nil {
			return nil, fmt.Errorf("read frame payload: %w", err)
		}
	}

	return &Frame{Type: ft, Payload: payload}, nil
}

// WriteFrame writes a complete frame. Safe for concurrent use.
func (c *Codec) WriteFrame(f *Frame) error {
	if len(f.Payload) > MaxPayloadSize {
		return fmt.Errorf("frame payload too large: %d > %d", len(f.Payload), MaxPayloadSize)
	}

	header := make([]byte, headerSize)
	header[0] = byte(f.Type)
	pl := uint32(len(f.Payload))
	header[1] = byte(pl >> 16)
	header[2] = byte(pl >> 8)
	header[3] = byte(pl)

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if _, err := c.rw.Write(header); err != nil {
		return fmt.Errorf("write frame header: %w", err)
	}
	if len(f.Payload) > 0 {
		if _, err := c.rw.Write(f.Payload); err != nil {
			return fmt.Errorf("write frame payload: %w", err)
		}
	}
	return nil
}

// DataHeader is the prefix on each yamux data stream.
type DataHeader struct {
	Slot  uint16
	Flags uint8 // FlagDataTCP or FlagDataUDP
}

// WriteDataHeader writes a 3-byte [slot:2B][flags:1B] prefix.
func WriteDataHeader(w io.Writer, h DataHeader) error {
	buf := make([]byte, DataHeaderSize)
	binary.BigEndian.PutUint16(buf, h.Slot)
	buf[2] = h.Flags
	_, err := w.Write(buf)
	return err
}

// ReadDataHeader reads a 3-byte [slot:2B][flags:1B] prefix.
func ReadDataHeader(r io.Reader) (DataHeader, error) {
	buf := make([]byte, DataHeaderSize)
	if _, err := io.ReadFull(r, buf); err != nil {
		return DataHeader{}, fmt.Errorf("read data header: %w", err)
	}
	return DataHeader{
		Slot:  binary.BigEndian.Uint16(buf),
		Flags: buf[2],
	}, nil
}

// Chunk IO: length-prefixed datagrams within a yamux stream (for UDP).
// Format: [2-byte big-endian length][payload ...]

// WriteChunk writes a length-prefixed chunk to w.
func WriteChunk(w io.Writer, data []byte) error {
	hdr := make([]byte, 2)
	binary.BigEndian.PutUint16(hdr, uint16(len(data)))
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}

// ReadChunk reads a length-prefixed chunk from r.
// Returns (nil, io.EOF) on a zero-length chunk (stream close signal).
func ReadChunk(r io.Reader) ([]byte, error) {
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint16(hdr)
	if length == 0 {
		return nil, io.EOF
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	return data, nil
}

// CopyChunks copies length-prefixed chunks from src to dst.
// Used by the server to bridge UDP data streams.
func CopyChunks(dst io.Writer, src io.Reader) error {
	for {
		chunk, err := ReadChunk(src)
		if err != nil {
			if err == io.EOF {
				return WriteChunk(dst, nil) // signal EOF to far end
			}
			return err
		}
		if err := WriteChunk(dst, chunk); err != nil {
			return err
		}
	}
}
