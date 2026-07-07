package relay

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/cwlnf/crfl/internal/protocol"
)

//go:embed dashboard.html
var dashboardHTML string

// StartWebConsole starts the HTTP dashboard on the given port.
func (s *Server) StartWebConsole(port int) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleDashboard)
	mux.HandleFunc("/api/status", s.handleAPIStatus)
	mux.HandleFunc("/api/clients", s.handleAPIClients)
	mux.HandleFunc("/api/slots", s.handleAPISlots)

	addr := net.JoinHostPort("", fmt.Sprintf("%d", port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("web console listen: %w", err)
	}
	log.Printf("web console: http://127.0.0.1:%d", port)

	go func() {
		<-s.ctx.Done()
		ln.Close()
	}()

	go http.Serve(ln, mux)
	return nil
}

type apiStatus struct {
	Uptime       string `json:"uptime"`
	MaxSlots     int    `json:"max_slots"`
	ActiveSlots  int    `json:"active_slots"`
	TotalClients int    `json:"total_clients"`
	ListenAddr   string `json:"listen_addr"`
	TUNMode      bool   `json:"tun_mode"`
	BytesRelayed uint64 `json:"bytes_relayed"`
}

type apiClient struct {
	ID          uint32 `json:"id"`
	Role        string `json:"role"`
	Slot        int    `json:"slot"`
	Proto       string `json:"proto"`
	Ports       []int  `json:"ports"`
	Remote      string `json:"remote"`
	ConnectedAt string `json:"connected_at"`
	LastPing    string `json:"last_ping"`
}

type apiSlot struct {
	Index   int       `json:"index"`
	OwnerID uint32    `json:"owner_id"`
	Peers   []apiPeer `json:"peers"`
	HasTUN  bool      `json:"has_tun"`
	VIP     string    `json:"vip,omitempty"`
}

type apiPeer struct {
	ID    uint32 `json:"id"`
	Proto string `json:"proto"`
	Ports []int  `json:"ports"`
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(dashboardHTML))
}

func (s *Server) handleAPIStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	usedSlots := 0
	for _, sl := range s.slots {
		if sl.OwnerID() != 0 {
			usedSlots++
		}
	}
	totalClients := len(s.clients)
	s.mu.RUnlock()

	writeJSON(w, apiStatus{
		Uptime:       time.Since(s.startTime).Round(time.Second).String(),
		MaxSlots:     s.config.MaxSlots,
		ActiveSlots:  usedSlots,
		TotalClients: totalClients,
		ListenAddr:   s.config.ListenAddr,
		TUNMode:      s.config.TUNMode,
		BytesRelayed: s.bytesRelayed.Load(),
	})
}

func (s *Server) handleAPIClients(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	clients := make([]apiClient, 0, len(s.clients))
	for _, cs := range s.clients {
		clients = append(clients, apiClient{
			ID:          cs.ID,
			Role:        roleName(cs.Role),
			Slot:        cs.Slot,
			Proto:       protoName(cs.Proto),
			Ports:       cs.Ports,
			Remote:      cs.Remote,
			ConnectedAt: cs.connectedAt.Format("15:04:05"),
			LastPing:    cs.lastPing.Format("15:04:05"),
		})
	}
	s.mu.RUnlock()
	writeJSON(w, clients)
}

func (s *Server) handleAPISlots(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	slots := make([]apiSlot, len(s.slots))
	for i, sl := range s.slots {
		peers := make([]apiPeer, 0, len(sl.Peers))
		for _, p := range sl.Peers {
			peers = append(peers, apiPeer{
				ID:    p.ID,
				Proto: protoName(p.Proto),
				Ports: p.Ports,
			})
		}
		slots[i] = apiSlot{
			Index:   sl.Index,
			OwnerID: sl.OwnerID(),
			Peers:   peers,
			HasTUN:  s.tunDev != nil,
		}
		if s.tunDev != nil && sl.OwnerID() != 0 {
			slots[i].VIP = s.tunDev.IPString(i)
		}
	}
	s.mu.RUnlock()
	writeJSON(w, slots)
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func roleName(r protocol.Role) string {
	switch r {
	case protocol.RoleForwarder:
		return "forwarder"
	case protocol.RoleListener:
		return "listener"
	default:
		return "unknown"
	}
}

func protoName(p protocol.ProtoFilter) string {
	switch p {
	case protocol.ProtoTCP:
		return "tcp"
	case protocol.ProtoUDP:
		return "udp"
	case protocol.ProtoBoth:
		return "tcp+udp"
	default:
		return "unknown"
	}
}
