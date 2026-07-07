package relay

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/cwlnf/crfl/internal/auth"
	"github.com/cwlnf/crfl/internal/protocol"
	"github.com/cwlnf/crfl/internal/tunnel"
)

// ClientConfig holds all crflc parameters.
type ClientConfig struct {
	ServerAddr string
	TLSConfig  *tls.Config
	Forward    int    // -f: local port to forward
	Listen     string // -l: local ports to listen on (comma-separated)
	TCPOnly    bool   // -t
	UDPOnly    bool   // -u
	SlotIndex  int    // -i: requested slot index, -1 = auto
	Password   string // -e
	TUNIP      string // virtual IP range in TUN mode
	Version    uint8  // protocol version
}

// Client is the crflc instance.
type Client struct {
	config      ClientConfig
	auth        *auth.Authenticator
	serverConn  net.Conn
	session     *yamux.Session
	codec       *protocol.Codec

	clientID      uint32
	assignedSlot  uint16
	assignedPorts []int
	assignedIP    string

	tunDev      *tunnel.TUNDevice
	udpStreams   map[string]net.Conn
	udpStreamsMu sync.Mutex

	reconnectCh chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc
}

// ParsePorts converts "7000,7010,7020,8000" to []int.
func ParsePorts(s string) ([]int, error) {
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	ports := make([]int, 0, len(parts))
	for _, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return nil, fmt.Errorf("invalid port %q: %w", p, err)
		}
		ports = append(ports, v)
	}
	return ports, nil
}

// ProtoFilter returns the protocol filter based on -t/-u flags.
func (c *ClientConfig) ProtoFilter() protocol.ProtoFilter {
	if c.TCPOnly {
		return protocol.ProtoTCP
	}
	if c.UDPOnly {
		return protocol.ProtoUDP
	}
	return protocol.ProtoBoth
}

func NewClient(cfg ClientConfig) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		config:     cfg,
		udpStreams:  make(map[string]net.Conn),
		reconnectCh: make(chan struct{}, 1),
		ctx:        ctx,
		cancel:     cancel,
	}
	if cfg.Password != "" {
		c.auth = auth.NewAuthenticator(cfg.Password)
	}
	return c
}

// Connect performs a single connection attempt and starts the data plane.
// It returns after the control channel is established. Use Serve() for a
// persistent connection with automatic reconnection.
func (c *Client) Connect() error { return c.connectOnce() }

// Serve connects and keeps reconnecting on failure until Close() is called.
func (c *Client) Serve() error {
	backoff := time.Second
	const maxBackoff = 30 * time.Second

	for {
		err := c.connectOnce()
		if err != nil {
			select {
			case <-c.ctx.Done():
				return nil
			default:
			}
			log.Printf("connection failed: %v, retrying in %v", err, backoff)
			select {
			case <-time.After(backoff):
			case <-c.ctx.Done():
				return nil
			}
			if backoff < maxBackoff {
				backoff *= 2
			}
			continue
		}

		backoff = time.Second
		select {
		case <-c.reconnectCh:
			log.Printf("connection lost, reconnecting...")
			c.cleanupSession()
		case <-c.ctx.Done():
			c.cleanupSession()
			return nil
		}
	}
}

func (c *Client) signalReconnect() {
	select {
	case c.reconnectCh <- struct{}{}:
	default:
	}
}

func (c *Client) cleanupSession() {
	c.udpStreamsMu.Lock()
	for k, s := range c.udpStreams {
		s.Close()
		delete(c.udpStreams, k)
	}
	c.udpStreamsMu.Unlock()
	if c.tunDev != nil {
		c.tunDev.Close()
		c.tunDev = nil
	}
	if c.session != nil {
		c.session.Close()
		c.session = nil
	}
	c.serverConn = nil
	c.codec = nil
}

// connectOnce performs a single connection attempt.
func (c *Client) connectOnce() error {
	dialer := net.Dialer{Timeout: 10 * time.Second}
	var err error
	if c.config.TLSConfig != nil {
		c.serverConn, err = tls.DialWithDialer(&dialer, "tcp", c.config.ServerAddr, c.config.TLSConfig)
	} else {
		c.serverConn, err = dialer.Dial("tcp", c.config.ServerAddr)
	}
	if err != nil {
		return fmt.Errorf("dial server: %w", err)
	}

	yamuxCfg := yamux.DefaultConfig()
	yamuxCfg.LogOutput = io.Discard
	yamuxCfg.KeepAliveInterval = 30 * time.Second
	c.session, err = yamux.Client(c.serverConn, yamuxCfg)
	if err != nil {
		c.serverConn.Close()
		return fmt.Errorf("yamux client: %w", err)
	}

	ctrlStream, err := c.session.Open()
	if err != nil {
		c.session.Close()
		return fmt.Errorf("open control stream: %w", err)
	}
	c.codec = protocol.NewCodec(ctrlStream)

	if err := c.handshake(); err != nil {
		c.session.Close()
		return err
	}

	if err := c.register(); err != nil {
		c.session.Close()
		return fmt.Errorf("register: %w", err)
	}

	// TUN mode: create local TUN device after registration.
	if c.assignedIP != "" && c.config.Forward == 0 {
		if err := c.setupTUN(); err != nil {
			c.session.Close()
			return fmt.Errorf("setup TUN: %w", err)
		}
	}

	pf := c.config.ProtoFilter()
	if c.config.Forward > 0 {
		if pf.Compatible(protocol.ProtoTCP) {
			go c.runForwarderTCP()
		}
		if pf.Compatible(protocol.ProtoUDP) {
			go c.runForwarderUDP()
		}
	} else if c.config.Listen != "" {
		log.Printf("listener ready for slot %d, ports=%v (proto=%d)",
			c.assignedSlot, c.assignedPorts, pf)
	}
	go c.handleDataStreams()
	go c.heartbeat()

	return nil
}

// Connected returns true when the client has an active session.
func (c *Client) Connected() bool {
	return c.session != nil && !c.session.IsClosed()
}

func (c *Client) handshake() error {
	flags := uint8(0)
	if c.config.TLSConfig != nil {
		flags |= protocol.FlagTLS
	}
	if c.config.TUNIP != "" {
		flags |= protocol.FlagTUN
	}
	if err := c.codec.WriteFrame(protocol.EncodeHello(protocol.HelloPayload{
		Version: c.config.Version,
		Flags:   flags,
	})); err != nil {
		return fmt.Errorf("write hello: %w", err)
	}

	f, err := c.codec.ReadFrame()
	if err != nil {
		return fmt.Errorf("read hello ack: %w", err)
	}
	if f.Type != protocol.FrameHelloAck {
		return fmt.Errorf("expected hello ack, got %02x", f.Type)
	}
	ack, _ := protocol.DecodeHelloAck(f)
	c.clientID = ack.ClientID

	if c.auth != nil {
		f, err = c.codec.ReadFrame()
		if err != nil {
			return fmt.Errorf("read auth challenge: %w", err)
		}
		if f.Type != protocol.FrameAuthChallenge {
			return fmt.Errorf("expected auth challenge, got %02x", f.Type)
		}
		response := c.auth.Respond(f.Payload)
		if err := c.codec.WriteFrame(protocol.EncodeAuthResponse(response)); err != nil {
			return fmt.Errorf("write auth response: %w", err)
		}
		f, err = c.codec.ReadFrame()
		if err != nil {
			return fmt.Errorf("read auth result: %w", err)
		}
		if f.Type != protocol.FrameAuthResult || f.Payload[0] != 0 {
			return protocol.ErrAuthFailed
		}
	}
	return nil
}

func (c *Client) register() error {
	role := protocol.RoleListener
	ports, _ := ParsePorts(c.config.Listen)
	if c.config.Forward > 0 {
		role = protocol.RoleForwarder
		ports = []int{c.config.Forward}
	}

	slotIdx := uint16(c.config.SlotIndex)
	if c.config.SlotIndex < 0 {
		slotIdx = 0xFFFF
	}

	if err := c.codec.WriteFrame(protocol.EncodeRegister(protocol.RegisterPayload{
		Role:      role,
		Proto:     c.config.ProtoFilter(),
		SlotIndex: slotIdx,
		Ports:     ports,
	})); err != nil {
		return fmt.Errorf("write register: %w", err)
	}

	f, err := c.codec.ReadFrame()
	if err != nil {
		return fmt.Errorf("read register ack: %w", err)
	}
	if f.Type == protocol.FrameError {
		return fmt.Errorf("server error: %s", string(f.Payload))
	}
	if f.Type != protocol.FrameRegisterAck {
		return fmt.Errorf("expected register ack, got %02x", f.Type)
	}

	ack, _ := protocol.DecodeRegisterAck(f)
	c.assignedSlot = ack.Slot
	c.assignedPorts = ack.Ports
	c.assignedIP = ack.VirtualIP

	logPrefix := "listener"
	if c.config.Forward > 0 {
		logPrefix = "forwarder"
	}
	log.Printf("%s registered, slot=%d, ports=%v, ip=%s",
		logPrefix, c.assignedSlot, c.assignedPorts, c.assignedIP)
	return nil
}

// --- TCP Forwarder ---

func (c *Client) runForwarderTCP() {
	addr := fmt.Sprintf(":%d", c.config.Forward)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Printf("forwarder tcp listen %s: %v", addr, err)
		return
	}
	defer ln.Close()
	log.Printf("forwarder (tcp) listening on %s", addr)

	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go c.handleForwardConnTCP(conn)
	}
}

func (c *Client) handleForwardConnTCP(localConn net.Conn) {
	defer localConn.Close()

	stream, err := c.session.Open()
	if err != nil {
		return
	}
	defer stream.Close()

	if err := protocol.WriteDataHeader(stream, protocol.DataHeader{
		Slot:  c.assignedSlot,
		Flags: protocol.FlagDataTCP,
	}); err != nil {
		return
	}

	bridge(localConn, stream)
}

// --- UDP Forwarder ---

func (c *Client) runForwarderUDP() {
	addr := &net.UDPAddr{Port: c.config.Forward}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		log.Printf("forwarder udp listen %s: %v", addr, err)
		return
	}
	defer conn.Close()
	log.Printf("forwarder (udp) listening on :%d", c.config.Forward)

	buf := make([]byte, 65535)
	for {
		n, remoteAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		go c.handleForwardDatagram(conn, remoteAddr, buf[:n])
	}
}

func (c *Client) handleForwardDatagram(udpConn *net.UDPConn, remoteAddr *net.UDPAddr, data []byte) {
	key := remoteAddr.String()

	c.udpStreamsMu.Lock()
	stream, ok := c.udpStreams[key]
	if !ok {
		var err error
		stream, err = c.session.Open()
		if err != nil {
			c.udpStreamsMu.Unlock()
			return
		}
		if err := protocol.WriteDataHeader(stream, protocol.DataHeader{
			Slot:  c.assignedSlot,
			Flags: protocol.FlagDataUDP,
		}); err != nil {
			stream.Close()
			c.udpStreamsMu.Unlock()
			return
		}
		c.udpStreams[key] = stream
		// Start reader goroutine for this stream.
		go c.handleUDPStreamReader(stream, udpConn, remoteAddr, key)
	}
	c.udpStreamsMu.Unlock()

	if err := protocol.WriteChunk(stream, data); err != nil {
		c.udpStreamsMu.Lock()
		delete(c.udpStreams, key)
		c.udpStreamsMu.Unlock()
		stream.Close()
	}
}

func (c *Client) handleUDPStreamReader(stream net.Conn, udpConn *net.UDPConn, remoteAddr *net.UDPAddr, key string) {
	defer func() {
		c.udpStreamsMu.Lock()
		delete(c.udpStreams, key)
		c.udpStreamsMu.Unlock()
		stream.Close()
	}()

	for {
		chunk, err := protocol.ReadChunk(stream)
		if err != nil {
			return
		}
		udpConn.WriteToUDP(chunk, remoteAddr)
	}
}

// --- Data stream handler (listener side) ---

func (c *Client) handleDataStreams() {
	for {
		stream, err := c.session.AcceptStream()
		if err != nil {
			c.signalReconnect()
			return
		}
		go c.handleDataStream(stream)
	}
}

func (c *Client) handleDataStream(stream net.Conn) {
	defer stream.Close()

	hdr, err := protocol.ReadDataHeader(stream)
	if err != nil {
		return
	}

	localPort := c.portForSlot(int(hdr.Slot))
	if localPort == 0 {
		return
	}

	isUDP := hdr.Flags&protocol.FlagDataUDP != 0
	if isUDP {
		c.handleDataStreamUDP(stream, localPort)
	} else {
		c.handleDataStreamTCP(stream, localPort)
	}
}

func (c *Client) handleDataStreamTCP(stream net.Conn, localPort int) {
	localConn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
	if err != nil {
		log.Printf("listener dial tcp 127.0.0.1:%d: %v", localPort, err)
		return
	}
	defer localConn.Close()
	bridge(stream, localConn)
}

func (c *Client) handleDataStreamUDP(stream net.Conn, localPort int) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: localPort}
	conn, err := net.DialUDP("udp", nil, remoteAddr)
	if err != nil {
		log.Printf("listener dial udp 127.0.0.1:%d: %v", localPort, err)
		return
	}
	defer conn.Close()

	done := make(chan struct{}, 2)

	// yamux stream → local UDP.
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			chunk, err := protocol.ReadChunk(stream)
			if err != nil {
				return
			}
			if _, err := conn.Write(chunk); err != nil {
				return
			}
		}
	}()

	// local UDP → yamux stream.
	go func() {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 65535)
		for {
			conn.SetReadDeadline(time.Now().Add(30 * time.Second))
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			if err := protocol.WriteChunk(stream, buf[:n]); err != nil {
				return
			}
		}
	}()

	<-done
}

func (c *Client) portForSlot(slot int) int {
	if len(c.assignedPorts) == 0 {
		return 0
	}
	// Single-port listener: always use the only port regardless of slot index.
	// The slot was already used by crfls to route to this listener.
	if len(c.assignedPorts) == 1 {
		return c.assignedPorts[0]
	}
	if slot < len(c.assignedPorts) {
		return c.assignedPorts[slot]
	}
	// Range mode: base port at last explicit entry + offset.
	base := c.assignedPorts[len(c.assignedPorts)-1]
	return base + (slot + 1 - len(c.assignedPorts))
}

func (c *Client) heartbeat() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if c.codec == nil {
				return
			}
			if err := c.codec.WriteFrame(protocol.EncodePing()); err != nil {
				c.signalReconnect()
				return
			}
		case <-c.ctx.Done():
			return
		}
	}
}

// setupTUN creates a local TUN device and opens a persistent yamux pipe to
// the server for bidirectional IP packet exchange.
func (c *Client) setupTUN() error {
	_, subnet, err := net.ParseCIDR(c.config.TUNIP)
	if err != nil {
		return fmt.Errorf("parse TUN IP range %q: %w", c.config.TUNIP, err)
	}

	assignedIP := net.ParseIP(c.assignedIP)
	if assignedIP == nil {
		return fmt.Errorf("invalid assigned IP: %s", c.assignedIP)
	}

	dev, err := tunnel.NewWithIP("crfl0", subnet, 1500, assignedIP)
	if err != nil {
		return fmt.Errorf("create client TUN: %w", err)
	}
	c.tunDev = dev

	// Open persistent TUN pipe to server.
	pipe, err := c.session.Open()
	if err != nil {
		return fmt.Errorf("open TUN pipe: %w", err)
	}

	if err := protocol.WriteDataHeader(pipe, protocol.DataHeader{
		Slot:  c.assignedSlot,
		Flags: 0, // TUN pipe identifier
	}); err != nil {
		pipe.Close()
		return fmt.Errorf("write TUN pipe header: %w", err)
	}

	log.Printf("TUN device %s created, IP=%s/%d, subnet=%s",
		dev.Name(), assignedIP, maskOnes(subnet.Mask), subnet)

	// local TUN → server.
	go func() {
		buf := make([]byte, 65535)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			if err := protocol.WriteChunk(pipe, buf[:n]); err != nil {
				return
			}
		}
	}()

	// server → local TUN.
	go func() {
		for {
			chunk, err := protocol.ReadChunk(pipe)
			if err != nil {
				return
			}
			if _, err := dev.Write(chunk); err != nil {
				return
			}
		}
	}()

	return nil
}

func maskOnes(mask net.IPMask) int {
	ones, _ := mask.Size()
	return ones
}

// Close shuts down the client gracefully.
func (c *Client) Close() error {
	c.cancel()
	if c.codec != nil {
		c.codec.WriteFrame(&protocol.Frame{Type: protocol.FrameDeregister})
	}
	c.udpStreamsMu.Lock()
	for _, s := range c.udpStreams {
		s.Close()
	}
	c.udpStreamsMu.Unlock()
	if c.tunDev != nil {
		c.tunDev.Close()
	}
	if c.session != nil {
		c.session.Close()
	}
	return nil
}

// Wait blocks until the client context is cancelled.
func (c *Client) Wait() {
	<-c.ctx.Done()
}
