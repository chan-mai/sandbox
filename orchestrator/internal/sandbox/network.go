package sandbox

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

const (
	hostVethPrefix = "sbxh-"
	nsVeth         = "veth0"
	hostNftTable   = "sandbox_vms"
	maxNetIndex    = 1<<14 - 1
	// 全VM共通, 復帰後ゲストのARPキャッシュ値と一致
	tapMAC = "02:00:00:00:00:01"
)

// VMごとの/30, index 0は未割り当て
var linkNet = netip.MustParsePrefix("10.200.0.0/16")

// ホストLAN, メタデータサーバ, マルチキャスト等
const blockedDestinations = "10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/4"

type ImageNetwork struct {
	Tap         string `json:"tap"`
	HostAddress string `json:"hostAddress"`
}

func netnsName(id string) string    { return "sbx-" + strings.TrimPrefix(id, "vm-") }
func hostVethName(id string) string { return hostVethPrefix + strings.TrimPrefix(id, "vm-") }

func linkAddrs(index int) (host, ns netip.Addr) {
	b := linkNet.Addr().As4()
	n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]) + uint32(index)*4
	host = netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n) + 1})
	ns = host.Next()
	return host, ns
}

func setupHostNetwork() error {
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1\n"), 0o644); err != nil {
		return err
	}
	return runInput(fmt.Sprintf(`table ip %[1]s
delete table ip %[1]s
table ip %[1]s {
  set blocked {
    type ipv4_addr
    flags interval
    elements = { %[2]s }
  }
  chain input {
    type filter hook input priority filter; policy accept;
    iifname "%[3]s*" ct state established,related accept
    iifname "%[3]s*" drop
  }
  chain forward {
    type filter hook forward priority filter; policy accept;
    iifname "%[3]s*" ip daddr @blocked drop
    iifname "%[3]s*" accept
    oifname "%[3]s*" ct state established,related accept
    oifname "%[3]s*" drop
  }
  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    ip saddr %[4]s oifname != "%[3]s*" masquerade
  }
}
`, hostNftTable, blockedDestinations, hostVethPrefix, linkNet), "nft", "-f", "-")
}

// 呼び出し側でe.mu取得済み
func (m *Manager) allocNetIndex(e *vmEntry) error {
	if e.vm.NetIndex != 0 {
		return nil
	}
	m.mu.Lock()
	used := map[int]bool{}
	for _, o := range m.vms {
		if o != e {
			used[o.vm.NetIndex] = true
		}
	}
	idx := 0
	for i := 1; i <= maxNetIndex; i++ {
		if !used[i] {
			idx = i
			break
		}
	}
	if idx != 0 {
		e.vm.NetIndex = idx
	}
	m.mu.Unlock()
	if idx == 0 {
		return fmt.Errorf("no free network index: %w", ErrNoCapacity)
	}
	return writeJSON(filepath.Join(e.dir, vmFile), e.vm)
}

// 呼び出し側でe.mu取得済み, ホスト再起動後の再作成含む
func (m *Manager) setupNetwork(e *vmEntry) error {
	gen, err := m.genOf(e.vm.Image)
	if err != nil {
		return err
	}
	nw := gen.img.Network
	if nw == nil {
		return nil
	}
	ns := netnsName(e.vm.ID)
	if _, err := os.Stat("/run/netns/" + ns); err == nil {
		return nil
	}
	if err := m.allocNetIndex(e); err != nil {
		return err
	}
	host, peer := linkAddrs(e.vm.NetIndex)
	veth := hostVethName(e.vm.ID)
	steps := [][]string{
		{"ip", "netns", "add", ns},
		{"ip", "-n", ns, "link", "set", "lo", "up"},
		{"ip", "-n", ns, "tuntap", "add", "dev", nw.Tap, "mode", "tap"},
		{"ip", "-n", ns, "link", "set", nw.Tap, "address", tapMAC},
		{"ip", "-n", ns, "addr", "add", nw.HostAddress, "dev", nw.Tap},
		{"ip", "-n", ns, "link", "set", nw.Tap, "up"},
		{"ip", "link", "add", veth, "type", "veth", "peer", "name", nsVeth, "netns", ns},
		{"ip", "addr", "add", host.String() + "/30", "dev", veth},
		{"ip", "link", "set", veth, "up"},
		{"ip", "-n", ns, "addr", "add", peer.String() + "/30", "dev", nsVeth},
		{"ip", "-n", ns, "link", "set", nsVeth, "up"},
		{"ip", "-n", ns, "route", "add", "default", "via", host.String()},
		{"ip", "netns", "exec", ns, "sysctl", "-qw", "net.ipv4.ip_forward=1"},
	}
	err = func() error {
		for _, s := range steps {
			if err := run(s[0], s[1:]...); err != nil {
				return err
			}
		}
		// ゲストIPは全VM共通, 名前空間内でveth側アドレスへ変換
		return runInput(fmt.Sprintf(`table ip sandbox {
  chain forward {
    type filter hook forward priority filter; policy drop;
    iifname "%[1]s" oifname "%[2]s" accept
    iifname "%[2]s" oifname "%[1]s" ct state established,related accept
  }
  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "%[2]s" masquerade
  }
}
`, nw.Tap, nsVeth), "ip", "netns", "exec", ns, "nft", "-f", "-")
	}()
	if err != nil {
		m.teardownNetwork(e)
		return fmt.Errorf("setup network for %s: %w", e.vm.ID, err)
	}
	return nil
}

// 名前空間削除でTAP, veth両端を同時削除, 世代不明のVMを含む
func (m *Manager) teardownNetwork(e *vmEntry) {
	ns := netnsName(e.vm.ID)
	if _, err := os.Stat("/run/netns/" + ns); errors.Is(err, os.ErrNotExist) {
		return
	}
	if err := run("ip", "netns", "del", ns); err != nil {
		m.log.Error("delete network namespace", "netns", ns, "err", err)
	}
}
