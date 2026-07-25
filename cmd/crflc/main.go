//命令解析入口

package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"

	"github.com/cwlnf/crfl/internal/relay"
	"github.com/cwlnf/crfl/internal/tlsutil"
)

func main() {
	server := flag.String("s", "", "server address (host:port or host)")
	port := flag.Int("p", 3862, "server port")
	fwd := flag.Int("f", 0, "forward local port (-f mode)")
	listen := flag.String("l", "", "listen local ports, comma-separated (-l mode)")
	tcpOnly := flag.Bool("t", false, "TCP only")
	udpOnly := flag.Bool("u", false, "UDP only")
	slotIdx := flag.Int("i", -1, "requested slot index")
	password := flag.String("e", "", "password for authentication")
	tunIP := flag.String("tun-ip", "", "virtual IP range for TUN mode")
	useTLS := flag.Bool("tls", false, "use TLS to connect to server")
	flag.Parse()

	if *server == "" {
		log.Fatal("-s server address is required")
	}
	if *fwd == 0 && *listen == "" && *tunIP == "" {
		log.Fatal("either -f, -l, or --tun-ip is required")
	}

	// When -l contains a CIDR (e.g. "192.168.1.0/24"), treat it as TUN IP range.
	listenPorts := *listen
	tunIPRange := *tunIP
	if strings.Contains(*listen, "/") {
		listenPorts = ""
		tunIPRange = *listen
	}

	cfg := relay.ClientConfig{
		ServerAddr: net.JoinHostPort(*server, fmt.Sprintf("%d", *port)),
		Forward:    *fwd,
		Listen:     listenPorts,
		TCPOnly:    *tcpOnly,
		UDPOnly:    *udpOnly,
		SlotIndex:  *slotIdx,
		Password:   *password,
		TUNIP:      tunIPRange,
		Version:    1,
	}

	if *useTLS {
		cfg.TLSConfig = tlsutil.ClientConfig()
	}

	client := relay.NewClient(cfg)

	// Graceful shutdown.
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt)
		<-sigCh
		log.Println("shutting down...")
		client.Close()
	}()

	if err := client.Serve(); err != nil {
		log.Fatalf("serve: %v", err)
	}
}
