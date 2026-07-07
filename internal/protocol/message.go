package protocol

import (
	"encoding/binary"
)

// --- Hello ---

type HelloPayload struct {
	Version uint8
	Flags   uint8
}

const (
	FlagTLS   uint8 = 0x01
	FlagTUN   uint8 = 0x04
)

func EncodeHello(p HelloPayload) *Frame {
	return &Frame{
		Type:    FrameHello,
		Payload: []byte{p.Version, p.Flags, 0, 0},
	}
}

func DecodeHello(f *Frame) (HelloPayload, error) {
	var p HelloPayload
	p.Version = f.Payload[0]
	p.Flags = f.Payload[1]
	return p, nil
}

// --- HelloAck ---

type HelloAckPayload struct {
	ClientID uint32
}

func EncodeHelloAck(p HelloAckPayload) *Frame {
	buf := make([]byte, 4)
	binary.BigEndian.PutUint32(buf, p.ClientID)
	return &Frame{Type: FrameHelloAck, Payload: buf}
}

func DecodeHelloAck(f *Frame) (HelloAckPayload, error) {
	return HelloAckPayload{ClientID: binary.BigEndian.Uint32(f.Payload)}, nil
}

// --- Auth ---

type AuthResult uint8

const (
	AuthOK        AuthResult = 0x00
	AuthWrongPass AuthResult = 0x01
)

func EncodeAuthChallenge(challenge []byte) *Frame {
	return &Frame{Type: FrameAuthChallenge, Payload: challenge}
}

func EncodeAuthResponse(response []byte) *Frame {
	return &Frame{Type: FrameAuthResponse, Payload: response}
}

func EncodeAuthResult(result AuthResult) *Frame {
	return &Frame{Type: FrameAuthResult, Payload: []byte{byte(result)}}
}

// --- Register ---

type RegisterPayload struct {
	Role      Role
	Proto     ProtoFilter
	SlotIndex uint16 // 0xFFFF = auto-assign
	Ports     []int
}

func EncodeRegister(p RegisterPayload) *Frame {
	// 1 + 1 + 2 + 1 + 2*len(Ports)
	buf := make([]byte, 5+2*len(p.Ports))
	buf[0] = byte(p.Role)
	buf[1] = byte(p.Proto)
	binary.BigEndian.PutUint16(buf[2:4], p.SlotIndex)
	buf[4] = byte(len(p.Ports))
	for i, port := range p.Ports {
		binary.BigEndian.PutUint16(buf[5+2*i:], uint16(port))
	}
	return &Frame{Type: FrameRegister, Payload: buf}
}

func DecodeRegister(f *Frame) (RegisterPayload, error) {
	p := RegisterPayload{
		Role:      Role(f.Payload[0]),
		Proto:     ProtoFilter(f.Payload[1]),
		SlotIndex: binary.BigEndian.Uint16(f.Payload[2:4]),
	}
	n := int(f.Payload[4])
	p.Ports = make([]int, n)
	for i := 0; i < n; i++ {
		p.Ports[i] = int(binary.BigEndian.Uint16(f.Payload[5+2*i:]))
	}
	return p, nil
}

// --- RegisterAck ---

type RegisterAckPayload struct {
	Slot      uint16
	Ports     []int
	// TUN mode
	VirtualIP string
}

func EncodeRegisterAck(p RegisterAckPayload) *Frame {
	vip := []byte(p.VirtualIP)
	// 2 (slot) + 1 (port count) + 2*N + 1 (vip len) + vip
	buf := make([]byte, 4+2*len(p.Ports)+len(vip))
	binary.BigEndian.PutUint16(buf[0:2], p.Slot)
	buf[2] = byte(len(p.Ports))
	for i, port := range p.Ports {
		binary.BigEndian.PutUint16(buf[3+2*i:], uint16(port))
	}
	offset := 3 + 2*len(p.Ports)
	buf[offset] = byte(len(vip))
	copy(buf[offset+1:], vip)
	return &Frame{Type: FrameRegisterAck, Payload: buf}
}

func DecodeRegisterAck(f *Frame) (RegisterAckPayload, error) {
	p := RegisterAckPayload{
		Slot: binary.BigEndian.Uint16(f.Payload[0:2]),
	}
	n := int(f.Payload[2])
	p.Ports = make([]int, n)
	for i := 0; i < n; i++ {
		p.Ports[i] = int(binary.BigEndian.Uint16(f.Payload[3+2*i:]))
	}
	offset := 3 + 2*n
	vipLen := int(f.Payload[offset])
	if vipLen > 0 {
		p.VirtualIP = string(f.Payload[offset+1 : offset+1+vipLen])
	}
	return p, nil
}

// --- Other control frames ---

func EncodeError(msg string) *Frame {
	return &Frame{Type: FrameError, Payload: []byte(msg)}
}

func EncodePing() *Frame {
	now := make([]byte, 8)
	binary.BigEndian.PutUint64(now, uint64(0))
	return &Frame{Type: FramePing, Payload: now}
}

func EncodePong() *Frame {
	return &Frame{Type: FramePong}
}

// SlotUpdate announces a change in slot topology.
type SlotUpdate struct {
	Slot    uint16
	Added   bool
	OwnerID uint32
}

func EncodeSlotUpdate(u SlotUpdate) *Frame {
	buf := make([]byte, 7)
	binary.BigEndian.PutUint16(buf[0:2], u.Slot)
	if u.Added {
		buf[2] = 1
	}
	binary.BigEndian.PutUint32(buf[3:7], u.OwnerID)
	return &Frame{Type: FrameSlotUpdate, Payload: buf}
}

func DecodeSlotUpdate(f *Frame) SlotUpdate {
	return SlotUpdate{
		Slot:    binary.BigEndian.Uint16(f.Payload[0:2]),
		Added:   f.Payload[2] == 1,
		OwnerID: binary.BigEndian.Uint32(f.Payload[3:7]),
	}
}
