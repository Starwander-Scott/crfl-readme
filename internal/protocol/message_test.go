package protocol

import (
	"bytes"
	"testing"
)

func TestProtoEqualCompatible(t *testing.T) {
	tests := []struct {
		a, b ProtoFilter
		ok   bool
	}{
		{ProtoBoth, ProtoTCP, true},
		{ProtoBoth, ProtoUDP, true},
		{ProtoBoth, ProtoBoth, true},
		{ProtoTCP, ProtoTCP, true},
		{ProtoUDP, ProtoUDP, true},
		{ProtoTCP, ProtoUDP, false},
		{ProtoUDP, ProtoTCP, false},
		{ProtoTCP, ProtoBoth, true},
		{ProtoUDP, ProtoBoth, true},
	}
	for _, tt := range tests {
		if got := tt.a.Compatible(tt.b); got != tt.ok {
			t.Errorf("%02x.Compatible(%02x) = %v, want %v", tt.a, tt.b, got, tt.ok)
		}
	}
}

func TestEncodeDecodeHello(t *testing.T) {
	h := HelloPayload{Version: 1, Flags: FlagTLS | FlagTUN}
	f := EncodeHello(h)
	if f.Type != FrameHello {
		t.Errorf("type: got %02x", FrameHello)
	}
	got, err := DecodeHello(f)
	if err != nil {
		t.Fatalf("DecodeHello: %v", err)
	}
	if got.Version != h.Version {
		t.Errorf("version: got %d, want %d", got.Version, h.Version)
	}
	if got.Flags != h.Flags {
		t.Errorf("flags: got %02x, want %02x", got.Flags, h.Flags)
	}
}

func TestEncodeDecodeHelloAck(t *testing.T) {
	h := HelloAckPayload{ClientID: 12345}
	f := EncodeHelloAck(h)
	got, _ := DecodeHelloAck(f)
	if got.ClientID != h.ClientID {
		t.Errorf("clientID: got %d, want %d", got.ClientID, h.ClientID)
	}
}

func TestEncodeDecodeRegister(t *testing.T) {
	r := RegisterPayload{
		Role:      RoleForwarder,
		Proto:     ProtoBoth,
		SlotIndex: 5,
		Ports:     []int{80, 443},
	}
	f := EncodeRegister(r)
	got, err := DecodeRegister(f)
	if err != nil {
		t.Fatalf("DecodeRegister: %v", err)
	}
	if got.Role != r.Role {
		t.Errorf("role: got %02x, want %02x", got.Role, r.Role)
	}
	if got.Proto != r.Proto {
		t.Errorf("proto: got %02x, want %02x", got.Proto, r.Proto)
	}
	if got.SlotIndex != r.SlotIndex {
		t.Errorf("slot: got %d, want %d", got.SlotIndex, r.SlotIndex)
	}
	if len(got.Ports) != len(r.Ports) {
		t.Fatalf("ports: got %v, want %v", got.Ports, r.Ports)
	}
	for i := range got.Ports {
		if got.Ports[i] != r.Ports[i] {
			t.Errorf("port[%d]: got %d, want %d", i, got.Ports[i], r.Ports[i])
		}
	}
}

func TestEncodeDecodeRegisterAck(t *testing.T) {
	tests := []struct {
		name string
		in   RegisterAckPayload
	}{
		{"basic", RegisterAckPayload{Slot: 3, Ports: []int{7000, 7010}, VirtualIP: ""}},
		{"with_ip", RegisterAckPayload{Slot: 0, Ports: []int{80}, VirtualIP: "192.168.1.5"}},
		{"empty_ports", RegisterAckPayload{Slot: 7, Ports: nil}},
	}
	for _, tt := range tests {
		f := EncodeRegisterAck(tt.in)
		got, err := DecodeRegisterAck(f)
		if err != nil {
			t.Errorf("%s: DecodeRegisterAck: %v", tt.name, err)
			continue
		}
		if got.Slot != tt.in.Slot {
			t.Errorf("%s: slot: got %d, want %d", tt.name, got.Slot, tt.in.Slot)
		}
		if len(got.Ports) != len(tt.in.Ports) {
			t.Errorf("%s: ports len: got %d, want %d", tt.name, len(got.Ports), len(tt.in.Ports))
		}
		if got.VirtualIP != tt.in.VirtualIP {
			t.Errorf("%s: ip: got %q, want %q", tt.name, got.VirtualIP, tt.in.VirtualIP)
		}
	}
}

func TestAuthFrames(t *testing.T) {
	challenge := make([]byte, 32)
	for i := range challenge {
		challenge[i] = byte(i)
	}

	f := EncodeAuthChallenge(challenge)
	if f.Type != FrameAuthChallenge {
		t.Errorf("challenge type: got %02x", FrameAuthChallenge)
	}
	if !bytes.Equal(f.Payload, challenge) {
		t.Error("challenge payload mismatch")
	}

	response := make([]byte, 32)
	for i := range response {
		response[i] = byte(255 - i)
	}
	f = EncodeAuthResponse(response)
	if f.Type != FrameAuthResponse {
		t.Errorf("response type: got %02x", FrameAuthResponse)
	}

	f = EncodeAuthResult(AuthOK)
	if f.Type != FrameAuthResult || f.Payload[0] != 0 {
		t.Error("auth ok encoding failed")
	}
	f = EncodeAuthResult(AuthWrongPass)
	if f.Type != FrameAuthResult || f.Payload[0] != 1 {
		t.Error("auth wrong pass encoding failed")
	}
}

func TestEncodeError(t *testing.T) {
	f := EncodeError("something went wrong")
	if f.Type != FrameError {
		t.Errorf("type: got %02x", FrameError)
	}
	if string(f.Payload) != "something went wrong" {
		t.Errorf("payload: got %q", string(f.Payload))
	}
}

func TestSlotUpdate(t *testing.T) {
	u := SlotUpdate{Slot: 42, Added: true, OwnerID: 99}
	f := EncodeSlotUpdate(u)
	got := DecodeSlotUpdate(f)
	if got.Slot != u.Slot || got.Added != u.Added || got.OwnerID != u.OwnerID {
		t.Errorf("mismatch: got %+v, want %+v", got, u)
	}

	u2 := SlotUpdate{Slot: 1, Added: false, OwnerID: 0}
	f2 := EncodeSlotUpdate(u2)
	got2 := DecodeSlotUpdate(f2)
	if got2.Slot != u2.Slot || got2.Added != u2.Added || got2.OwnerID != u2.OwnerID {
		t.Errorf("mismatch: got %+v, want %+v", got2, u2)
	}
}

func TestPingPong(t *testing.T) {
	f := EncodePing()
	if f.Type != FramePing {
		t.Errorf("ping type: got %02x", FramePing)
	}

	f = EncodePong()
	if f.Type != FramePong {
		t.Errorf("pong type: got %02x", FramePong)
	}
}
