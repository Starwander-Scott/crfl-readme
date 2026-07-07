// Package protocol defines the control protocol between crfls and crflc.
// All control messages are length-prefixed binary frames sent over yamux stream 0.
package protocol

import "fmt"

// FrameType identifies the kind of control message.
type FrameType uint8

const (
	// Handshake (0x00-0x0F)
	FrameHello         FrameType = 0x00
	FrameHelloAck      FrameType = 0x01
	FrameAuthChallenge FrameType = 0x02
	FrameAuthResponse  FrameType = 0x03
	FrameAuthResult    FrameType = 0x04

	// Registration (0x10-0x1F)
	FrameRegister    FrameType = 0x10
	FrameRegisterAck FrameType = 0x11
	FrameDeregister  FrameType = 0x12

	// Control (0x30-0x3F)
	FramePing       FrameType = 0x30
	FramePong       FrameType = 0x31
	FrameSlotUpdate FrameType = 0x32
	FrameError      FrameType = 0x3F
)

// Role describes which side of a relay the client plays.
type Role uint8

const (
	RoleForwarder Role = 0x01
	RoleListener  Role = 0x02
)

// ProtoFilter restricts traffic to a specific transport protocol.
type ProtoFilter uint8

const (
	ProtoBoth ProtoFilter = 0x03
	ProtoTCP  ProtoFilter = 0x01
	ProtoUDP  ProtoFilter = 0x02
)

func (p ProtoFilter) Compatible(other ProtoFilter) bool {
	return p&other != 0
}

var (
	ErrAuthFailed    = fmt.Errorf("authentication failed")
	ErrSlotOccupied  = fmt.Errorf("slot already occupied")
	ErrNoFreeSlot    = fmt.Errorf("no free slot available")
	ErrAmbiguousSlot = fmt.Errorf("multiple slots available, specify -i")
	ErrProtocolMismatch = fmt.Errorf("protocol mismatch between forwarder and listener")
)

// Frame is a decoded control message.
type Frame struct {
	Type    FrameType
	Payload []byte
}

// Data stream header: 2 bytes slot index + 1 byte flags.
const DataHeaderSize = 3

// Data stream flags.
const (
	FlagDataTCP uint8 = 0x01
	FlagDataUDP uint8 = 0x02
)
