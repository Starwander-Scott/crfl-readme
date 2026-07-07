//go:build linux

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
	ones, _ := subnet.Mask.Size()
	addr := fmt.Sprintf("%s/%d", ip.String(), ones)

	if err := exec.Command("ip", "addr", "add", addr, "dev", name).Run(); err != nil {
		return fmt.Errorf("ip addr add: %w", err)
	}
	if err := exec.Command("ip", "link", "set", name, "up").Run(); err != nil {
		return fmt.Errorf("ip link set up: %w", err)
	}
	if mtu > 0 {
		if err := exec.Command("ip", "link", "set", "mtu", fmt.Sprint(mtu), "dev", name).Run(); err != nil {
			return fmt.Errorf("ip link set mtu: %w", err)
		}
	}
	return nil
}

func waterOffset() int { return 0 }
