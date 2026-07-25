package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"

	"github.com/cwlnf/crfl/internal/relay"
	"github.com/cwlnf/crfl/internal/tlsutil"
	"github.com/cwlnf/crfl/internal/tunnel"
)

func main() {
	port := flag.Int("p", 3862, "listen port")
	certs := flag.String("s", "", "TLS cert:key pairs (comma-separated)")
	maxSlots := flag.Int("n", 1, "max listening clients (slots)")
	tunMode := flag.Bool("t", false, "TUN device mode")
	password := flag.String("e", "", "password for authentication")
	webPort := flag.Int("web", 0, "web console port (0=disabled)")
	flag.Parse()

	cfg := relay.ServerConfig{
		ListenAddr:     net.JoinHostPort("0.0.0.0", fmt.Sprintf("%d", *port)),
		MaxSlots:       *maxSlots,
		TUNMode:        *tunMode,
		Password:       *password,
		WebConsolePort: *webPort,
	}

	// TLS.
	if *certs != "" {
		pairs, err := tlsutil.ParseCertSpec(*certs)
		if err != nil {
			log.Fatalf("parse TLS certs: %v", err)
		}
		tlsCfg, err := tlsutil.ServerConfig(pairs)
		if err != nil {
			log.Fatalf("load TLS config: %v", err)
		}
		cfg.TLSConfig = tlsCfg
		log.Printf("TLS enabled with %d cert pair(s)", len(pairs))
	}

	srv := relay.NewServer(cfg)

	// TUN device.
	if *tunMode {
		_, subnet, _ := net.ParseCIDR("192.168.1.1/24")
		dev, err := tunnel.New("crfl%d", subnet, 1500)
		if err != nil {
			log.Fatalf("create TUN device: %v", err)
		}
		defer dev.Close()
		srv.SetTUNDevice(dev)
		log.Printf("TUN device %s created", dev.Name())
	}

	// Graceful shutdown.
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt)
		<-sigCh
		srv.Shutdown()
	}()

	if err := srv.Run(); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
