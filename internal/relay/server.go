package relay

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/cwlnf/crfl/internal/auth"
	"github.com/cwlnf/crfl/internal/protocol"
	"github.com/cwlnf/crfl/internal/tunnel"
)

// ServerConfig holds all crfls parameters.
type ServerConfig struct {
	ListenAddr      string
	TLSConfig       *tls.Config
	MaxSlots        int
	TUNMode         bool
	Password        string
	WebConsolePort  int // 0 = disabled
}

// Server is the crfls relay server.
type Server struct {
	config  ServerConfig
	auth    *auth.Authenticator
	tunDev  *tunnel.TUNDevice
	nextID  atomic.Uint32

	mu       sync.RWMutex
	clients  map[uint32]*ClientSession
	slots    []*Slot
	tunPipes map[uint32]net.Conn // listener clientID → TUN pipe stream

	startTime    time.Time
	bytesRelayed atomic.Uint64
	activeConns  atomic.Int64

	ctx    context.Context
	cancel context.CancelFunc
}

// ClientSession represents a connected crflc instance.
type ClientSession struct {
	ID       uint32
	Session  *yamux.Session // yamux multiplexed session
	Codec    *protocol.Codec
	Role     protocol.Role
	Proto    protocol.ProtoFilter
	Slot     int    // occupied slot index, -1 if none
	Ports    []int  // ports registered by this client
	Remote   string // remote address

	connectedAt time.Time
	lastPing    time.Time
	ctx         context.Context
	cancel      context.CancelFunc
}

// SetTUNDevice attaches a TUN device for TUN mode operation.
func (s *Server) SetTUNDevice(dev *tunnel.TUNDevice) {
	s.tunDev = dev
}

func NewServer(cfg ServerConfig) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		config:    cfg,
		clients:   make(map[uint32]*ClientSession),
		slots:     make([]*Slot, cfg.MaxSlots),
		startTime: time.Now(),
		ctx:       ctx,
		cancel:    cancel,
	}
	s.tunPipes = make(map[uint32]net.Conn)
	if cfg.Password != "" {
		s.auth = auth.NewAuthenticator(cfg.Password)
	}
	for i := 0; i < cfg.MaxSlots; i++ {
		s.slots[i] = NewSlot(i)
	}
	return s
}

// Run starts accepting connections. Blocks until Shutdown is called.
func (s *Server) Run() error {
	var ln net.Listener
	var err error

	if s.config.TLSConfig != nil {
		ln, err = tls.Listen("tcp", s.config.ListenAddr, s.config.TLSConfig)
	} else {
		ln, err = net.Listen("tcp", s.config.ListenAddr)
	}
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer ln.Close()

	log.Printf("crfls listening on %s (max slots=%d, tun=%v)", s.config.ListenAddr, s.config.MaxSlots, s.config.TUNMode)

	// Web console.
	if s.config.WebConsolePort > 0 {
		if err := s.StartWebConsole(s.config.WebConsolePort); err != nil {
			return fmt.Errorf("web console: %w", err)
		}
	}

	// TUN read loop.
	if s.tunDev != nil {
		go s.tunReadLoop()
	}

	// Close the listener when shutdown is requested.
	go func() {
		<-s.ctx.Done()
		ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
				s.drainClients()
				return nil
			default:
				log.Printf("accept error: %v", err)
				continue
			}
		}
		go s.handleConn(conn)
	}
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown() {
	log.Println("server shutting down...")
	s.cancel()
}

func (s *Server) drainClients() {
	s.mu.RLock()
	clients := make([]*ClientSession, 0, len(s.clients))
	for _, cs := range s.clients {
		clients = append(clients, cs)
	}
	s.mu.RUnlock()

	var wg sync.WaitGroup
	for _, cs := range clients {
		wg.Add(1)
		go func(cs *ClientSession) {
			defer wg.Done()
			cs.Codec.WriteFrame(protocol.EncodeError("server shutting down"))
			time.Sleep(100 * time.Millisecond)
			cs.Session.Close()
		}(cs)
	}
	wg.Wait()
	log.Println("server stopped")
}

func (s *Server) handleConn(rawConn net.Conn) {
	// Wrap raw TCP in yamux server-side session.
	yamuxCfg := yamux.DefaultConfig()
	yamuxCfg.LogOutput = io.Discard
	yamuxCfg.KeepAliveInterval = 30 * time.Second
	session, err := yamux.Server(rawConn, yamuxCfg)
	if err != nil {
		log.Printf("yamux server error: %v", err)
		rawConn.Close()
		return
	}

	// Accept stream 0 — the control stream.
	ctrlStream, err := session.AcceptStream()
	if err != nil {
		log.Printf("accept control stream: %v", err)
		session.Close()
		return
	}

	codec := protocol.NewCodec(ctrlStream)
	clientID := s.nextID.Add(1)

	// Handshake.
	if err := s.handshake(codec, session); err != nil {
		log.Printf("handshake client %d: %v", clientID, err)
		session.Close()
		return
	}

	cs := &ClientSession{
		ID:          clientID,
		Session:     session,
		Codec:       codec,
		Slot:        -1,
		Remote:      rawConn.RemoteAddr().String(),
		connectedAt: time.Now(),
		lastPing:    time.Now(),
	}
	cs.ctx, cs.cancel = context.WithCancel(s.ctx)

	s.mu.Lock()
	s.clients[clientID] = cs
	s.mu.Unlock()

	log.Printf("client %d connected", clientID)

	// Handle data streams.
	go s.handleDataStreams(cs)

	// Control loop: read frames from stream 0.
	s.controlLoop(cs)
}

func (s *Server) handshake(codec *protocol.Codec, session *yamux.Session) error {
	// 1. Read FrameHello.
	f, err := codec.ReadFrame()
	if err != nil {
		return fmt.Errorf("read hello: %w", err)
	}
	if f.Type != protocol.FrameHello {
		return fmt.Errorf("expected hello, got %02x", f.Type)
	}

	// 2. Send FrameHelloAck.
	// The clientID will be set after handshake; temporary ID for now.
	if err := codec.WriteFrame(protocol.EncodeHelloAck(protocol.HelloAckPayload{ClientID: 0})); err != nil {
		return fmt.Errorf("write hello ack: %w", err)
	}

	// 3. Auth (if password is set).
	if s.auth != nil {
		challenge, err := s.auth.GenerateChallenge()
		if err != nil {
			return fmt.Errorf("generate challenge: %w", err)
		}
		if err := codec.WriteFrame(protocol.EncodeAuthChallenge(challenge)); err != nil {
			return fmt.Errorf("write auth challenge: %w", err)
		}

		f, err = codec.ReadFrame()
		if err != nil {
			return fmt.Errorf("read auth response: %w", err)
		}
		if f.Type != protocol.FrameAuthResponse {
			return fmt.Errorf("expected auth response, got %02x", f.Type)
		}

		if !s.auth.Verify(challenge, f.Payload) {
			codec.WriteFrame(protocol.EncodeAuthResult(protocol.AuthWrongPass))
			return protocol.ErrAuthFailed
		}
		codec.WriteFrame(protocol.EncodeAuthResult(protocol.AuthOK))
	}

	return nil
}

func (s *Server) handleRegister(cs *ClientSession, f *protocol.Frame) error {
	reg, err := protocol.DecodeRegister(f)
	if err != nil {
		return fmt.Errorf("decode register: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cs.Role = reg.Role
	cs.Proto = reg.Proto
	cs.Ports = reg.Ports

	if reg.Role == protocol.RoleListener {
		return s.registerListener(cs, reg)
	}
	return s.registerForwarder(cs, reg)
}

func (s *Server) registerListener(cs *ClientSession, reg protocol.RegisterPayload) error {
	requestedSlot := int(reg.SlotIndex)

	// Try requested slot first, then auto-assign.
	if requestedSlot >= 0 && requestedSlot < len(s.slots) {
		slot := s.slots[requestedSlot]
		if slot.Owner != nil {
			return protocol.ErrSlotOccupied
		}
		slot.SetOwner(cs)
		cs.Slot = requestedSlot
	} else {
		// Auto-assign first free slot.
		for i, slot := range s.slots {
			if slot.Owner == nil {
				slot.SetOwner(cs)
				cs.Slot = i
				break
			}
		}
		if cs.Slot < 0 {
			return protocol.ErrNoFreeSlot
		}
	}

	ack := protocol.RegisterAckPayload{
		Slot:  uint16(cs.Slot),
		Ports: reg.Ports,
	}
	// Assign virtual IP in TUN mode.
	if s.config.TUNMode && s.tunDev != nil {
		if ip := s.tunDev.AllocateIP(cs.Slot); ip != nil {
			ack.VirtualIP = ip.String()
		}
	}

	log.Printf("listener %d registered on slot %d, ports=%v", cs.ID, cs.Slot, reg.Ports)
	return cs.Codec.WriteFrame(protocol.EncodeRegisterAck(ack))
}

func (s *Server) registerForwarder(cs *ClientSession, reg protocol.RegisterPayload) error {
	targetSlot := int(reg.SlotIndex)
	if targetSlot < 0 || targetSlot >= len(s.slots) {
		return fmt.Errorf("invalid slot index: %d", targetSlot)
	}

	slot := s.slots[targetSlot]
	if !slot.IsCompatible(reg.Proto) {
		return protocol.ErrProtocolMismatch
	}

	slot.AddPeer(cs)
	cs.Slot = targetSlot

	ack := protocol.RegisterAckPayload{
		Slot:  uint16(targetSlot),
		Ports: reg.Ports,
	}

	log.Printf("forwarder %d registered on slot %d, proto=%d", cs.ID, targetSlot, reg.Proto)
	return cs.Codec.WriteFrame(protocol.EncodeRegisterAck(ack))
}

func (s *Server) controlLoop(cs *ClientSession) {
	defer s.cleanup(cs)

	f, err := cs.Codec.ReadFrame()
	if err != nil {
		log.Printf("client %d read register: %v", cs.ID, err)
		return
	}
	if f.Type != protocol.FrameRegister {
		log.Printf("client %d expected register, got %02x", cs.ID, f.Type)
		return
	}
	if err := s.handleRegister(cs, f); err != nil {
		log.Printf("client %d register error: %v", cs.ID, err)
		cs.Codec.WriteFrame(protocol.EncodeError(err.Error()))
		return
	}

	// Main control loop.
	for {
		f, err := cs.Codec.ReadFrame()
		if err != nil {
			return
		}
		cs.lastPing = time.Now()

		switch f.Type {
		case protocol.FramePing:
			cs.Codec.WriteFrame(protocol.EncodePong())
		case protocol.FrameDeregister:
			return
		case protocol.FramePong:
			// no-op
		case protocol.FrameRegister:
			// Re-registration (e.g., role change) — not supported for now.
			cs.Codec.WriteFrame(protocol.EncodeError("already registered"))
		default:
			log.Printf("client %d unknown frame type: %02x", cs.ID, f.Type)
		}
	}
}

func (s *Server) handleDataStreams(cs *ClientSession) {
	for {
		stream, err := cs.Session.AcceptStream()
		if err != nil {
			return
		}
		go s.routeDataStream(cs, stream)
	}
}

func (s *Server) routeDataStream(src *ClientSession, stream net.Conn) {
	defer stream.Close()

	hdr, err := protocol.ReadDataHeader(stream)
	if err != nil {
		return
	}

	slotIndex := int(hdr.Slot)
	if slotIndex >= len(s.slots) {
		return
	}

	s.mu.RLock()
	slot := s.slots[slotIndex]
	s.mu.RUnlock()

	if slot == nil {
		return
	}

	isUDP := hdr.Flags&protocol.FlagDataUDP != 0

	// TUN mode: this stream is the listener's TUN pipe.
	// IP packets arrive as length-prefixed chunks.
	if s.tunDev != nil && src.Role == protocol.RoleListener && hdr.Flags == 0 {
		s.mu.Lock()
		s.tunPipes[src.ID] = stream
		s.mu.Unlock()

		for {
			chunk, err := protocol.ReadChunk(stream)
			if err != nil {
				break
			}
			if _, err := s.tunDev.Write(chunk); err != nil {
				break
			}
		}

		s.mu.Lock()
		delete(s.tunPipes, src.ID)
		s.mu.Unlock()
		return
	}

	if src.Role == protocol.RoleForwarder {
		owner := slot.OwnerID()
		s.mu.RLock()
		cs, ok := s.clients[owner]
		s.mu.RUnlock()
		if !ok {
			return
		}

		destStream, err := cs.Session.Open()
		if err != nil {
			return
		}
		defer destStream.Close()

		if err := protocol.WriteDataHeader(destStream, hdr); err != nil {
			return
		}
		if isUDP {
			s.countedBridgeUDP(stream, destStream)
		} else {
			s.countedBridge(stream, destStream)
		}
	} else if src.Role == protocol.RoleListener && s.tunDev == nil {
		// Non-TUN mode: fan out to all forwarders.
		slot.mu.RLock()
		peers := make([]*ClientSession, len(slot.Peers))
		copy(peers, slot.Peers)
		slot.mu.RUnlock()

		for _, peer := range peers {
			destStream, err := peer.Session.Open()
			if err != nil {
				continue
			}

			if err := protocol.WriteDataHeader(destStream, hdr); err != nil {
				destStream.Close()
				continue
			}

			if isUDP {
				go func(dest net.Conn) {
					defer dest.Close()
					protocol.CopyChunks(&writeCounter{dest, &s.bytesRelayed}, stream)
				}(destStream)
			} else {
				go func(dest net.Conn) {
					defer dest.Close()
					io.Copy(&writeCounter{dest, &s.bytesRelayed}, stream)
				}(destStream)
			}
		}
	}
}

// tunReadLoop reads IP packets from the server TUN device and sends them
// through the persistent TUN pipe to the matching listener.
func (s *Server) tunReadLoop() {
	buf := make([]byte, 65535)
	for {
		n, err := s.tunDev.Read(buf)
		if err != nil {
			log.Printf("tun read: %v", err)
			return
		}
		if n == 0 {
			continue
		}

		pkt := make([]byte, n)
		copy(pkt, buf[:n])

		dstIP := tunnel.ExtractDstIP(pkt)
		if dstIP == nil {
			continue
		}

		slotIdx := s.tunDev.LookupSlot(dstIP)
		if slotIdx < 0 {
			continue
		}

		s.mu.RLock()
		if slotIdx >= len(s.slots) {
			s.mu.RUnlock()
			continue
		}
		ownerID := s.slots[slotIdx].OwnerID()
		pipe := s.tunPipes[ownerID]
		s.mu.RUnlock()

		if ownerID == 0 || pipe == nil {
			continue
		}

		if err := protocol.WriteChunk(pipe, pkt); err != nil {
			s.mu.Lock()
			delete(s.tunPipes, ownerID)
			s.mu.Unlock()
		}
	}
}

func (s *Server) cleanup(cs *ClientSession) {
	cs.cancel()
	s.mu.Lock()
	delete(s.clients, cs.ID)
	delete(s.tunPipes, cs.ID)

	if cs.Slot >= 0 && cs.Slot < len(s.slots) {
		slot := s.slots[cs.Slot]
		if cs.Role == protocol.RoleListener {
			slot.ClearOwner()
			// Release virtual IP in TUN mode.
			if s.tunDev != nil {
				s.tunDev.ReleaseIP(cs.Slot)
			}
		} else {
			slot.RemovePeer(cs.ID)
		}
	}
	s.mu.Unlock()

	cs.Session.Close()
	log.Printf("client %d disconnected", cs.ID)
}

// ServerSnapshot is a thread-safe snapshot of server state for the web console.
type ServerSnapshot struct {
	Uptime       string          `json:"uptime"`
	MaxSlots     int             `json:"maxSlots"`
	TUNMode      bool            `json:"tunMode"`
	BytesRelayed uint64          `json:"bytesRelayed"`
	ActiveConns  int64           `json:"activeConns"`
	ClientCount  int             `json:"clientCount"`
	Slots        []SlotSnapshot  `json:"slots"`
	Clients      []ClientSnapshot `json:"clients"`
}

// SlotSnapshot is a read-only view of a slot.
type SlotSnapshot struct {
	Index   int    `json:"index"`
	OwnerID uint32 `json:"ownerId"`
	Peers   int    `json:"peers"`
	Proto   string `json:"proto"`
	VIP     string `json:"vip,omitempty"`
}

// ClientSnapshot is a read-only view of a connected client.
type ClientSnapshot struct {
	ID          uint32 `json:"id"`
	Role        string `json:"role"`
	Slot        int    `json:"slot"`
	Proto       string `json:"proto"`
	Ports       []int  `json:"ports"`
	Remote      string `json:"remote"`
	ConnectedAt string `json:"connectedAt"`
	LastPing    string `json:"lastPing"`
}

// Snapshot returns a consistent, thread-safe view of server state.
func (s *Server) Snapshot() ServerSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	snap := ServerSnapshot{
		Uptime:       time.Since(s.startTime).Round(time.Second).String(),
		MaxSlots:     len(s.slots),
		TUNMode:      s.config.TUNMode,
		BytesRelayed: s.bytesRelayed.Load(),
		ActiveConns:  s.activeConns.Load(),
		ClientCount:  len(s.clients),
		Slots:        make([]SlotSnapshot, len(s.slots)),
		Clients:      make([]ClientSnapshot, 0, len(s.clients)),
	}

	for i, slot := range s.slots {
		ss := SlotSnapshot{
			Index: i,
			Peers: len(slot.Peers),
		}
		if slot.Owner != nil {
			ss.OwnerID = slot.Owner.ID
			ss.Proto = protoStr(slot.Owner.Proto)
		}
		if s.tunDev != nil && slot.Owner != nil {
			ss.VIP = s.tunDev.IPString(i)
		}
		snap.Slots[i] = ss
	}

	for _, cs := range s.clients {
		snap.Clients = append(snap.Clients, ClientSnapshot{
			ID:          cs.ID,
			Role:        roleStr(cs.Role),
			Slot:        cs.Slot,
			Proto:       protoStr(cs.Proto),
			Ports:       cs.Ports,
			Remote:      cs.Remote,
			ConnectedAt: cs.connectedAt.Format(time.RFC3339),
			LastPing:    cs.lastPing.Format(time.RFC3339),
		})
	}

	return snap
}

func roleStr(r protocol.Role) string {
	switch r {
	case protocol.RoleForwarder:
		return "forwarder"
	case protocol.RoleListener:
		return "listener"
	default:
		return "unknown"
	}
}

func protoStr(p protocol.ProtoFilter) string {
	switch p {
	case protocol.ProtoTCP:
		return "TCP"
	case protocol.ProtoUDP:
		return "UDP"
	case protocol.ProtoBoth:
		return "TCP+UDP"
	default:
		return "unknown"
	}
}

// writeCounter wraps an io.Writer and counts bytes written.
type writeCounter struct {
	w io.Writer
	n *atomic.Uint64
}

func (c *writeCounter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(uint64(n))
	return n, err
}

// countedBridgeUDP copies length-prefixed chunks bidirectionally, counting bytes.
func (s *Server) countedBridgeUDP(a, b net.Conn) {
	done := make(chan struct{}, 2)
	s.activeConns.Add(1)
	go func() {
		protocol.CopyChunks(&writeCounter{a, &s.bytesRelayed}, b)
		done <- struct{}{}
	}()
	go func() {
		protocol.CopyChunks(b, a)
		done <- struct{}{}
	}()
	<-done
	s.activeConns.Add(-1)
	a.Close()
	b.Close()
}

// countedBridge performs bidirectional copy between two connections, counting bytes.
func (s *Server) countedBridge(a, b net.Conn) {
	done := make(chan struct{}, 2)
	s.activeConns.Add(1)
	go func() {
		io.Copy(&writeCounter{a, &s.bytesRelayed}, b)
		done <- struct{}{}
	}()
	go func() {
		io.Copy(b, a)
		done <- struct{}{}
	}()
	<-done
	s.activeConns.Add(-1)
	a.Close()
	b.Close()
}

// bridgeUDP copies length-prefixed chunks bidirectionally between two connections.
func bridgeUDP(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		protocol.CopyChunks(a, b)
		done <- struct{}{}
	}()
	go func() {
		protocol.CopyChunks(b, a)
		done <- struct{}{}
	}()
	<-done
	a.Close()
	b.Close()
}

// bridge performs bidirectional copy between two connections.
func bridge(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		io.Copy(a, b)
		done <- struct{}{}
	}()
	go func() {
		io.Copy(b, a)
		done <- struct{}{}
	}()
	<-done
	a.Close()
	b.Close()
}
