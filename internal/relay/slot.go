package relay

import (
	"sync"

	"github.com/cwlnf/crfl/internal/protocol"
)

// Slot is a virtual channel that connects forwarders to one listener.
// It is the core routing primitive of crfl.
type Slot struct {
	Index int
	Owner *ClientSession // the listener occupying this slot
	Peers []*ClientSession // forwarders connected to this slot

	mu sync.RWMutex
}

// NewSlot creates an empty slot.
func NewSlot(index int) *Slot {
	return &Slot{
		Index: index,
		Peers: make([]*ClientSession, 0),
	}
}

// SetOwner assigns a listener to this slot.
func (s *Slot) SetOwner(c *ClientSession) {
	s.mu.Lock()
	s.Owner = c
	s.mu.Unlock()
}

// ClearOwner removes the listener from this slot.
func (s *Slot) ClearOwner() {
	s.mu.Lock()
	s.Owner = nil
	s.mu.Unlock()
}

// AddPeer registers a forwarder on this slot.
func (s *Slot) AddPeer(c *ClientSession) {
	s.mu.Lock()
	s.Peers = append(s.Peers, c)
	s.mu.Unlock()
}

// RemovePeer unregisters a forwarder from this slot.
func (s *Slot) RemovePeer(clientID uint32) {
	s.mu.Lock()
	for i, p := range s.Peers {
		if p.ID == clientID {
			s.Peers = append(s.Peers[:i], s.Peers[i+1:]...)
			break
		}
	}
	s.mu.Unlock()
}

// OwnerID returns the owner's client ID, or 0 if unoccupied.
func (s *Slot) OwnerID() uint32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.Owner == nil {
		return 0
	}
	return s.Owner.ID
}

// IsCompatible checks whether a new client's protocol filter is compatible
// with what's already registered on this slot.
func (s *Slot) IsCompatible(pf protocol.ProtoFilter) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.Owner != nil && !s.Owner.Proto.Compatible(pf) {
		return false
	}
	for _, peer := range s.Peers {
		if !peer.Proto.Compatible(pf) {
			return false
		}
	}
	return true
}
