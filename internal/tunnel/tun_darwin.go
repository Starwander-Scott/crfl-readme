//go:build darwin

package tunnel

import (
	"fmt"
	"net"
	"os/exec"

	"github.com/songgao/water"
)

func openTUN(name string) (readWriteCloser, string, error) {
	cfg := water.Config{
		DeviceType: water.TUN,
	}
	cfg.Name = name
	iface, err := water.New(cfg)
	if err != nil {
		return nil, "", err
	}
	return iface, iface.Name(), nil
}

func setupPlatform(name string, ip net.IP, subnet *net.IPNet, mtu int) error {
	addr := ip.String()
	mask := net.IP(subnet.Mask).String()

	if err := exec.Command("ifconfig", name, addr, "netmask", mask, "up").Run(); err != nil {
		return fmt.Errorf("ifconfig up: %w", err)
	}
	if mtu > 0 {
		if err := exec.Command("ifconfig", name, "mtu", fmt.Sprint(mtu)).Run(); err != nil {
			return fmt.Errorf("ifconfig mtu: %w", err)
		}
	}
	return nil
}

func waterOffset() int { return 4 }
