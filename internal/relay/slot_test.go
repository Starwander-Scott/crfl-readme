package relay

import (
	"testing"

	"github.com/cwlnf/crfl/internal/protocol"
)

func TestNewSlot(t *testing.T) {
	s := NewSlot(3)
	if s.Index != 3 {
		t.Errorf("index: got %d, want 3", s.Index)
	}
	if s.OwnerID() != 0 {
		t.Errorf("new slot should have no owner")
	}
}

func TestSlotSetClearOwner(t *testing.T) {
	s := NewSlot(0)
	if s.OwnerID() != 0 {
		t.Error("new slot should have no owner")
	}

	cs := &ClientSession{ID: 42}
	s.SetOwner(cs)
	if s.OwnerID() != 42 {
		t.Errorf("owner: got %d, want 42", s.OwnerID())
	}

	s.ClearOwner()
	if s.OwnerID() != 0 {
		t.Errorf("owner after clear: got %d, want 0", s.OwnerID())
	}
}

func TestSlotAddRemovePeer(t *testing.T) {
	s := NewSlot(1)
	p1 := &ClientSession{ID: 10}
	p2 := &ClientSession{ID: 20}
	p3 := &ClientSession{ID: 30}

	s.AddPeer(p1)
	s.AddPeer(p2)
	s.AddPeer(p3)

	s.mu.RLock()
	if len(s.Peers) != 3 {
		t.Errorf("peers count: got %d, want 3", len(s.Peers))
	}
	s.mu.RUnlock()

	s.RemovePeer(20)

	s.mu.RLock()
	if len(s.Peers) != 2 {
		t.Errorf("peers after remove: got %d, want 2", len(s.Peers))
	}
	s.mu.RUnlock()

	// Removing non-existent peer should not panic.
	s.RemovePeer(999)
}

func TestSlotRemoveFirstPeer(t *testing.T) {
	s := NewSlot(0)
	s.AddPeer(&ClientSession{ID: 1})
	s.AddPeer(&ClientSession{ID: 2})
	s.RemovePeer(1)

	s.mu.RLock()
	if len(s.Peers) != 1 || s.Peers[0].ID != 2 {
		t.Errorf("after removing first: peers=%v", s.Peers)
	}
	s.mu.RUnlock()
}

func TestSlotIsCompatible(t *testing.T) {
	// Empty slot is always compatible.
	s := NewSlot(0)
	if !s.IsCompatible(protocol.ProtoTCP) {
		t.Error("empty slot should be compatible with TCP")
	}
	if !s.IsCompatible(protocol.ProtoUDP) {
		t.Error("empty slot should be compatible with UDP")
	}

	// Add TCP-only owner.
	owner := &ClientSession{ID: 1, Proto: protocol.ProtoTCP}
	s.SetOwner(owner)

	if !s.IsCompatible(protocol.ProtoTCP) {
		t.Error("TCP slot should be compatible with TCP forwarder")
	}
	if !s.IsCompatible(protocol.ProtoBoth) {
		t.Error("TCP slot should be compatible with Both forwarder")
	}
	if s.IsCompatible(protocol.ProtoUDP) {
		t.Error("TCP slot should NOT be compatible with UDP-only forwarder")
	}
}

func TestSlotIsCompatibleBoth(t *testing.T) {
	s := NewSlot(0)
	owner := &ClientSession{ID: 1, Proto: protocol.ProtoBoth}
	s.SetOwner(owner)

	if !s.IsCompatible(protocol.ProtoTCP) {
		t.Error("Both slot should be compatible with TCP")
	}
	if !s.IsCompatible(protocol.ProtoUDP) {
		t.Error("Both slot should be compatible with UDP")
	}
	if !s.IsCompatible(protocol.ProtoBoth) {
		t.Error("Both slot should be compatible with Both")
	}
}

func TestSlotIsCompatibleMultiPeer(t *testing.T) {
	s := NewSlot(0)
	s.SetOwner(&ClientSession{ID: 1, Proto: protocol.ProtoTCP})
	s.AddPeer(&ClientSession{ID: 2, Proto: protocol.ProtoTCP})

	if !s.IsCompatible(protocol.ProtoTCP) {
		t.Error("slot with TCP peers should be compatible with TCP")
	}
	// Even though owner and peer are TCP, adding a UDP-only peer should fail.
	if s.IsCompatible(protocol.ProtoUDP) {
		t.Error("slot with TCP peers should NOT be compatible with UDP-only")
	}
}

func TestParsePorts(t *testing.T) {
	tests := []struct {
		input    string
		expected []int
	}{
		{"", nil},
		{"80", []int{80}},
		{"7000,7010,7020", []int{7000, 7010, 7020}},
		{"80,443,8080", []int{80, 443, 8080}},
	}
	for _, tt := range tests {
		got, err := ParsePorts(tt.input)
		if err != nil {
			t.Errorf("ParsePorts(%q): %v", tt.input, err)
			continue
		}
		if len(got) != len(tt.expected) {
			t.Errorf("ParsePorts(%q): len=%d, want %d", tt.input, len(got), len(tt.expected))
			continue
		}
		for i := range got {
			if got[i] != tt.expected[i] {
				t.Errorf("ParsePorts(%q)[%d]: %d, want %d", tt.input, i, got[i], tt.expected[i])
			}
		}
	}
}

func TestParsePortsInvalid(t *testing.T) {
	_, err := ParsePorts("abc")
	if err == nil {
		t.Error("expected error for invalid port")
	}
}

func TestProtoFilter(t *testing.T) {
	cfg := &ClientConfig{}
	if pf := cfg.ProtoFilter(); pf != protocol.ProtoBoth {
		t.Errorf("default: got %02x, want ProtoBoth", pf)
	}

	cfg.TCPOnly = true
	if pf := cfg.ProtoFilter(); pf != protocol.ProtoTCP {
		t.Errorf("tcp-only: got %02x, want ProtoTCP", pf)
	}

	cfg.TCPOnly = false
	cfg.UDPOnly = true
	if pf := cfg.ProtoFilter(); pf != protocol.ProtoUDP {
		t.Errorf("udp-only: got %02x, want ProtoUDP", pf)
	}
}
