//go:build windows

package tunnel

import (
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"

	"github.com/songgao/water"
)

func openTUN(name string) (readWriteCloser, string, error) {
	cfg := water.Config{
		DeviceType: water.TUN,
	}
	cfg.InterfaceName = name
	iface, err := water.New(cfg)
	if err != nil {
		return nil, "", err
	}
	return iface, iface.Name(), nil
}

func setupPlatform(name string, ip net.IP, subnet *net.IPNet, mtu int) error {
	addr := ip.String()
	ones, _ := subnet.Mask.Size()
	maskStr := maskToDotted(ones)

	cmd := exec.Command("netsh", "interface", "ip", "set", "address",
		"name="+name, "static", addr, maskStr)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("netsh set address: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if mtu > 0 {
		mtuCmd := exec.Command("netsh", "interface", "ipv4", "set", "subinterface",
			name, "mtu="+strconv.Itoa(mtu), "store=persistent")
		mtuCmd.Run()
	}
	return nil
}

func waterOffset() int { return 0 }

func maskToDotted(ones int) string {
	mask := net.CIDRMask(ones, 32)
	return fmt.Sprintf("%d.%d.%d.%d", mask[0], mask[1], mask[2], mask[3])
}
