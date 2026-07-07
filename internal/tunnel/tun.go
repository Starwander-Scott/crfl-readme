package tunnel

import (
	"fmt"
	"net"
	"sync"
)

// TUNDevice wraps a TUN virtual network interface.
type TUNDevice struct {
	rwc    readWriteCloser
	name   string
	subnet *net.IPNet

	mu          sync.Mutex
	assignedIPs map[int]net.IP // slotIndex → IP
}

// readWriteCloser is the interface we need from the underlying TUN device.
type readWriteCloser interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
}

// New creates a TUN device and configures the given subnet on it, assigning
// the first available IP (.1 or nextIP after the network address).
func New(name string, subnet *net.IPNet, mtu int) (*TUNDevice, error) {
	return newWithIP(name, subnet, mtu, nil)
}

// NewWithIP creates a TUN device with a specific IP address assigned.
func NewWithIP(name string, subnet *net.IPNet, mtu int, ip net.IP) (*TUNDevice, error) {
	return newWithIP(name, subnet, mtu, ip)
}

func newWithIP(name string, subnet *net.IPNet, mtu int, ip net.IP) (*TUNDevice, error) {
	rwc, actualName, err := openTUN(name)
	if err != nil {
		return nil, fmt.Errorf("create TUN device: %w", err)
	}

	targetIP := ip
	if targetIP == nil {
		targetIP = nextIP(subnet.IP)
	}

	if err := setupPlatform(actualName, targetIP, subnet, mtu); err != nil {
		rwc.Close()
		return nil, fmt.Errorf("configure TUN device: %w", err)
	}

	return &TUNDevice{
		rwc:         rwc,
		name:        actualName,
		subnet:      subnet,
		assignedIPs: make(map[int]net.IP),
	}, nil
}

// Name returns the OS-assigned interface name.
func (t *TUNDevice) Name() string { return t.name }

// Read reads an IP packet from the TUN device.
func (t *TUNDevice) Read(buf []byte) (int, error) {
	n, err := t.rwc.Read(buf)
	if err != nil {
		return 0, err
	}
	offset := waterOffset()
	if n <= offset {
		return 0, nil
	}
	copy(buf, buf[offset:n])
	return n - offset, nil
}

// Write writes an IP packet to the TUN device.
func (t *TUNDevice) Write(pkt []byte) (int, error) {
	if offset := waterOffset(); offset > 0 {
		full := make([]byte, offset+len(pkt))
		full[0], full[1], full[2], full[3] = 0, 0, 0, 2 // AF_INET
		copy(full[offset:], pkt)
		return t.rwc.Write(full)
	}
	return t.rwc.Write(pkt)
}

// Close shuts down the TUN device.
func (t *TUNDevice) Close() error {
	return t.rwc.Close()
}

// ExtractDstIP returns the destination IP from an IPv4 packet header.
func ExtractDstIP(pkt []byte) net.IP {
	if len(pkt) < 20 {
		return nil
	}
	return net.IPv4(pkt[16], pkt[17], pkt[18], pkt[19])
}

// AllocateIP assigns an IP to a slot from the subnet pool.
func (t *TUNDevice) AllocateIP(slotIndex int) net.IP {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.subnet == nil {
		return nil
	}

	base := t.subnet.IP.To4()
	if base == nil {
		return nil
	}

	for i := 2; i < 255; i++ {
		candidate := net.IPv4(base[0], base[1], base[2], byte(i))
		if !t.ipUsed(candidate) {
			t.assignedIPs[slotIndex] = candidate
			return candidate
		}
	}
	return nil
}

// ReleaseIP frees the IP assigned to a slot.
func (t *TUNDevice) ReleaseIP(slotIndex int) {
	t.mu.Lock()
	delete(t.assignedIPs, slotIndex)
	t.mu.Unlock()
}

// LookupSlot finds the slot index for a given destination IP.
func (t *TUNDevice) LookupSlot(ip net.IP) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	ip = ip.To4()
	for slot, assigned := range t.assignedIPs {
		if assigned.Equal(ip) {
			return slot
		}
	}
	return -1
}

// IPString returns the virtual IP assigned to a slot, or empty string.
func (t *TUNDevice) IPString(slotIndex int) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ip, ok := t.assignedIPs[slotIndex]; ok {
		return ip.String()
	}
	return ""
}

func (t *TUNDevice) ipUsed(ip net.IP) bool {
	for _, assigned := range t.assignedIPs {
		if assigned.Equal(ip) {
			return true
		}
	}
	return false
}

// nextIP returns the next IP address in sequence.
func nextIP(ip net.IP) net.IP {
	v := ip.To4()
	if v == nil {
		return ip
	}
	next := make(net.IP, 4)
	copy(next, v)
	next[3]++
	return next
}
