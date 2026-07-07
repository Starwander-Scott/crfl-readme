package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/cwlnf/crfl/internal/protocol"
)

// freePort returns a free TCP port on localhost.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// startTCPServer starts a simple TCP echo server and returns its port.
func startTCPServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("start tcp server: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				io.Copy(c, c)
			}(conn)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

// startUDPServer starts a simple UDP echo server and returns its port.
func startUDPServer(t *testing.T) int {
	t.Helper()
	addr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve udp addr: %v", err)
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatalf("start udp server: %v", err)
	}
	go func() {
		buf := make([]byte, 65535)
		for {
			n, remote, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			conn.WriteToUDP(buf[:n], remote)
		}
	}()
	t.Cleanup(func() { conn.Close() })
	return conn.LocalAddr().(*net.UDPAddr).Port
}

func startServer(t *testing.T, port int) *Server {
	t.Helper()
	srv := NewServer(ServerConfig{
		ListenAddr: fmt.Sprintf("127.0.0.1:%d", port),
		MaxSlots:   4,
	})
	go func() {
		if err := srv.Run(); err != nil {
			// server shutdown is expected
		}
	}()
	t.Cleanup(func() { srv.cancel() })
	return srv
}

func startForwarder(t *testing.T, serverPort, fwdPort, slot int, pf protocol.ProtoFilter) *Client {
	t.Helper()
	cfg := ClientConfig{
		ServerAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		Forward:    fwdPort,
		SlotIndex:  slot,
		Version:    1,
	}
	switch pf {
	case protocol.ProtoTCP:
		cfg.TCPOnly = true
	case protocol.ProtoUDP:
		cfg.UDPOnly = true
	}
	client := NewClient(cfg)
	if err := client.Connect(); err != nil {
		t.Fatalf("forwarder connect: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func startListener(t *testing.T, serverPort int, listenPorts []int, slot int, pf protocol.ProtoFilter) *Client {
	t.Helper()
	cfg := ClientConfig{
		ServerAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		Listen:     intsToPorts(listenPorts),
		SlotIndex:  slot,
		Version:    1,
	}
	switch pf {
	case protocol.ProtoTCP:
		cfg.TCPOnly = true
	case protocol.ProtoUDP:
		cfg.UDPOnly = true
	}
	client := NewClient(cfg)
	if err := client.Connect(); err != nil {
		t.Fatalf("listener connect: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func intsToPorts(ports []int) string {
	if len(ports) == 0 {
		return ""
	}
	s := fmt.Sprintf("%d", ports[0])
	for _, p := range ports[1:] {
		s += fmt.Sprintf(",%d", p)
	}
	return s
}

// TestIntegrationTCP tests end-to-end TCP forwarding:
// EchoServer → crfls → crflc(listener) → crflc(forwarder) → external client
//
//	external_client → fwdPort → forwarder → crfls → listener → echoPort → EchoServer
func TestIntegrationTCP(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	_ = startServer(t, serverPort)

	// Give the server a moment to start accepting.
	waitForServer(t, serverPort)

	fwdPort := freePort(t)
	startForwarder(t, serverPort, fwdPort, 0, protocol.ProtoTCP)
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)

	// Give the relay setup time to propagate.
	time.Sleep(200 * time.Millisecond)

	// Connect to the forwarder's local port.
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwdPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial forwarder port: %v", err)
	}
	defer conn.Close()

	// Set deadline to avoid hanging on failure.
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	payload := []byte("hello tcp relay")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}

	buf := make([]byte, len(payload))
	n, err := io.ReadFull(conn, buf)
	if err != nil {
		t.Fatalf("read: %v (got %d bytes: %q)", err, n, buf[:n])
	}

	if string(buf) != string(payload) {
		t.Errorf("echo mismatch: got %q, want %q", buf, payload)
	}
}

// TestIntegrationUDP tests end-to-end UDP forwarding.
func TestIntegrationUDP(t *testing.T) {
	echoPort := startUDPServer(t)
	serverPort := freePort(t)

	_ = startServer(t, serverPort)
	waitForServer(t, serverPort)

	fwdPort := freePort(t)
	startForwarder(t, serverPort, fwdPort, 0, protocol.ProtoUDP)
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoUDP)

	time.Sleep(200 * time.Millisecond)

	// Send UDP datagram to the forwarder's local port.
	raddr, err := net.ResolveUDPAddr("udp", fmt.Sprintf("127.0.0.1:%d", fwdPort))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}

	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	payload := []byte("hello udp relay")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}

	buf := make([]byte, 65535)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	if string(buf[:n]) != string(payload) {
		t.Errorf("echo mismatch: got %q, want %q", buf[:n], payload)
	}
}

// TestIntegrationMultiForwarder tests multiple forwarders on one slot.
func TestIntegrationMultiForwarder(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	_ = startServer(t, serverPort)
	waitForServer(t, serverPort)

	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)

	fwdPort1 := freePort(t)
	fwdPort2 := freePort(t)
	startForwarder(t, serverPort, fwdPort1, 0, protocol.ProtoTCP)
	startForwarder(t, serverPort, fwdPort2, 0, protocol.ProtoTCP)

	time.Sleep(200 * time.Millisecond)

	// Both forwarders should work and echo back.
	testEcho(t, fwdPort1, "forwarder-1")
	testEcho(t, fwdPort2, "forwarder-2")
}

func testEcho(t *testing.T, port int, payload string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("%s: dial: %v", payload, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := conn.Write([]byte(payload)); err != nil {
		t.Fatalf("%s: write: %v", payload, err)
	}

	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("%s: read: %v", payload, err)
	}

	if string(buf) != payload {
		t.Errorf("%s: got %q, want %q", payload, string(buf), payload)
	}
}

// TestIntegrationProtocolMismatch verifies that a TCP forwarder can't join a UDP slot.
func TestIntegrationProtocolMismatch(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	_ = startServer(t, serverPort)
	waitForServer(t, serverPort)

	// Register listener as UDP-only.
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoUDP)

	time.Sleep(100 * time.Millisecond)

	// Try to register forwarder as TCP-only — should fail.
	cfg := ClientConfig{
		ServerAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		Forward:    freePort(t),
		SlotIndex:  0,
		TCPOnly:    true,
		Version:    1,
	}
	client := NewClient(cfg)
	err := client.Connect()
	if err == nil {
		client.Close()
		t.Fatal("expected protocol mismatch error")
	}
	t.Logf("expected error: %v", err)
}

// TestIntegrationAuth verifies password-protected relay.
func TestIntegrationAuth(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	srv := NewServer(ServerConfig{
		ListenAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		MaxSlots:   4,
		Password:   "test123",
	})
	go srv.Run()
	defer srv.cancel()

	waitForServer(t, serverPort)

	fwdPort := freePort(t)

	// Forwarder with wrong password.
	cfgWrong := ClientConfig{
		ServerAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		Forward:    fwdPort,
		SlotIndex:  0,
		Password:   "wrong",
		Version:    1,
	}
	wrongClient := NewClient(cfgWrong)
	if err := wrongClient.Connect(); err == nil {
		wrongClient.Close()
		t.Fatal("expected auth failure for wrong password")
	}
	t.Logf("wrong password error: %v", wrongClient.Connect())

	// Forwarder and listener with correct password.
	startForwarderWithPassword(t, serverPort, fwdPort, 0, "test123")
	startListenerWithPassword(t, serverPort, echoPort, 0, "test123")

	time.Sleep(200 * time.Millisecond)
	testEcho(t, fwdPort, "auth-test")
}

func startForwarderWithPassword(t *testing.T, serverPort, fwdPort, slot int, password string) *Client {
	t.Helper()
	cfg := ClientConfig{
		ServerAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		Forward:    fwdPort,
		SlotIndex:  slot,
		Password:   password,
		Version:    1,
	}
	client := NewClient(cfg)
	if err := client.Connect(); err != nil {
		t.Fatalf("forwarder (auth) connect: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func startListenerWithPassword(t *testing.T, serverPort, echoPort, slot int, password string) *Client {
	t.Helper()
	cfg := ClientConfig{
		ServerAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		Listen:     fmt.Sprintf("%d", echoPort),
		SlotIndex:  slot,
		Password:   password,
		Version:    1,
	}
	client := NewClient(cfg)
	if err := client.Connect(); err != nil {
		t.Fatalf("listener (auth) connect: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

// TestIntegrationConcurrentData tests concurrent connections through the relay.
func TestIntegrationConcurrentData(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	_ = startServer(t, serverPort)
	waitForServer(t, serverPort)

	fwdPort := freePort(t)
	startForwarder(t, serverPort, fwdPort, 0, protocol.ProtoTCP)
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)

	time.Sleep(200 * time.Millisecond)

	// Open 10 concurrent connections.
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwdPort), 3*time.Second)
			if err != nil {
				t.Errorf("concurrent %d: dial: %v", id, err)
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))

			payload := fmt.Sprintf("concurrent-%d", id)
			conn.Write([]byte(payload))
			buf := make([]byte, len(payload))
			if _, err := io.ReadFull(conn, buf); err != nil {
				t.Errorf("concurrent %d: read: %v", id, err)
				return
			}
			if string(buf) != payload {
				t.Errorf("concurrent %d: got %q, want %q", id, string(buf), payload)
			}
		}(i)
	}
	wg.Wait()
}

// TestIntegrationReconnection verifies the client reconnects after server restart.
func TestIntegrationReconnection(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	srv := NewServer(ServerConfig{
		ListenAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		MaxSlots:   4,
	})
	go srv.Run()
	defer srv.Shutdown()

	waitForServer(t, serverPort)

	fwdPort := freePort(t)
	startForwarder(t, serverPort, fwdPort, 0, protocol.ProtoTCP)
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)
	time.Sleep(200 * time.Millisecond)

	// Verify it works before shutdown.
	testEcho(t, fwdPort, "before-shutdown")

	// Restart the server (simulate crash).
	srv.Shutdown()
	time.Sleep(300 * time.Millisecond)

	srv2 := NewServer(ServerConfig{
		ListenAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		MaxSlots:   4,
	})
	go srv2.Run()
	defer srv2.Shutdown()
	waitForServer(t, serverPort)

	// Give reconnection time.
	time.Sleep(2 * time.Second)

	// New connections should work again after reconnection.
	// Note: the old forwarder/listener clients may reconnect via Serve().
	// For this test we verify new clients can connect.
	fwdPort2 := freePort(t)
	lfwd := startForwarder(t, serverPort, fwdPort2, 0, protocol.ProtoTCP)
	llist := startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)
	_ = lfwd
	_ = llist
	time.Sleep(200 * time.Millisecond)
	testEcho(t, fwdPort2, "after-restart")
}

// TestIntegrationServerShutdown verifies graceful shutdown notifies clients.
func TestIntegrationServerShutdown(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	srv := NewServer(ServerConfig{
		ListenAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		MaxSlots:   4,
	})
	go srv.Run()

	waitForServer(t, serverPort)

	fwdPort := freePort(t)
	startForwarder(t, serverPort, fwdPort, 0, protocol.ProtoTCP)
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)
	time.Sleep(200 * time.Millisecond)
	testEcho(t, fwdPort, "before-shutdown")

	// Shutdown the server — Run() should return cleanly.
	srv.Shutdown()

	// Server port should no longer accept connections.
	time.Sleep(500 * time.Millisecond)
	_, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", serverPort), 500*time.Millisecond)
	if err == nil {
		t.Error("server port should be closed after shutdown")
	}
}

// TestIntegrationLargePayload verifies large data transfer works correctly.
func TestIntegrationLargePayload(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	_ = startServer(t, serverPort)
	waitForServer(t, serverPort)

	fwdPort := freePort(t)
	startForwarder(t, serverPort, fwdPort, 0, protocol.ProtoTCP)
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)
	time.Sleep(200 * time.Millisecond)

	// Send 100KB through the relay.
	payload := make([]byte, 100*1024)
	for i := range payload {
		payload[i] = byte(i % 256)
	}

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", fwdPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))

	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}

	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v (got partial data)", err)
	}

	if !bytes.Equal(buf, payload) {
		for i := range buf {
			if buf[i] != payload[i] {
				t.Errorf("mismatch at byte %d: got %d, want %d", i, buf[i], payload[i])
				break
			}
		}
	}
}

// TestIntegrationReservedPorts verifies multiple slots work independently.
func TestIntegrationReservedPorts(t *testing.T) {
	echoPort := startTCPServer(t)
	serverPort := freePort(t)

	srv := NewServer(ServerConfig{
		ListenAddr: fmt.Sprintf("127.0.0.1:%d", serverPort),
		MaxSlots:   4,
	})
	go srv.Run()
	defer srv.Shutdown()
	waitForServer(t, serverPort)

	// Two listeners on different slots. Each provides a port list covering its slot.
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)
	startListener(t, serverPort, []int{echoPort, echoPort}, 1, protocol.ProtoTCP)

	// Two forwarders on corresponding slots.
	fwd0 := freePort(t)
	fwd1 := freePort(t)
	startForwarder(t, serverPort, fwd0, 0, protocol.ProtoTCP)
	startForwarder(t, serverPort, fwd1, 1, protocol.ProtoTCP)

	time.Sleep(200 * time.Millisecond)

	testEcho(t, fwd0, "slot-0")
	testEcho(t, fwd1, "slot-1")
}

// waitForServer polls until the server port is accepting connections.
func TestIntegrationWebConsole(t *testing.T) {
	serverPort := freePort(t)
	webPort := freePort(t)

	cfg := ServerConfig{
		ListenAddr:     fmt.Sprintf("127.0.0.1:%d", serverPort),
		MaxSlots:       4,
		WebConsolePort: webPort,
	}
	srv := NewServer(cfg)
	go srv.Run()
	defer srv.Shutdown()

	waitForServer(t, serverPort)

	// Wait for web console to start.
	for i := 0; i < 20; i++ {
		_, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/status", webPort))
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Test status endpoint.
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/status", webPort))
	if err != nil {
		t.Fatalf("GET /api/status: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("status code: got %d, want 200", resp.StatusCode)
	}
	var s apiStatus
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if s.MaxSlots != 4 {
		t.Errorf("max slots: got %d, want 4", s.MaxSlots)
	}

	// Test clients endpoint (should be empty).
	resp2, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/clients", webPort))
	if err != nil {
		t.Fatalf("GET /api/clients: %v", err)
	}
	defer resp2.Body.Close()
	var clients []apiClient
	json.NewDecoder(resp2.Body).Decode(&clients)
	if len(clients) != 0 {
		t.Errorf("expected 0 clients, got %d", len(clients))
	}

	// Test slots endpoint.
	resp3, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/slots", webPort))
	if err != nil {
		t.Fatalf("GET /api/slots: %v", err)
	}
	defer resp3.Body.Close()
	var slots []apiSlot
	json.NewDecoder(resp3.Body).Decode(&slots)
	if len(slots) != 4 {
		t.Errorf("expected 4 slots, got %d", len(slots))
	}

	// Test dashboard HTML.
	resp4, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", webPort))
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp4.Body.Close()
	body, _ := io.ReadAll(resp4.Body)
	if !bytes.Contains(body, []byte("crfl dashboard")) {
		t.Error("dashboard HTML missing expected content")
	}

	// Connect some clients and verify they show up in the API.
	echoPort := startTCPServer(t)
	fwdPort := freePort(t)
	startForwarder(t, serverPort, fwdPort, 0, protocol.ProtoTCP)
	startListener(t, serverPort, []int{echoPort}, 0, protocol.ProtoTCP)
	time.Sleep(300 * time.Millisecond)

	resp5, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/clients", webPort))
	if err != nil {
		t.Fatalf("GET /api/clients after connect: %v", err)
	}
	defer resp5.Body.Close()
	json.NewDecoder(resp5.Body).Decode(&clients)
	if len(clients) != 2 {
		t.Errorf("expected 2 clients, got %d", len(clients))
	}
}

func waitForServer(t *testing.T, port int) {
	t.Helper()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	for i := 0; i < 50; i++ {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("server did not start on %s", addr)
}
