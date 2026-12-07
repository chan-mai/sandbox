package sandbox

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/chan-mai/sandbox/orchestrator/internal/egress"
)

const (
	hostVethPrefix = "sbxh-"
	nsVeth         = "veth0"
	hostNftTable   = "sandbox_vms"
	maxNetIndex    = 1<<14 - 1
	// 全VM共通, 復帰後ゲストのARPキャッシュ値と一致
	tapMAC        = "02:00:00:00:00:01"
	egressLogFile = "egress.log"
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
    iifname "%[3]s*" tcp dport { %[5]d, %[6]d, %[7]d } accept
    iifname "%[3]s*" udp dport %[7]d accept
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
`, hostNftTable, blockedDestinations, hostVethPrefix, linkNet, egress.HTTPPort, egress.HTTPSPort, egress.DNSPort), "nft", "-f", "-")
}

// 呼び出し側でe.mu取得済み
func (m *Manager) allocNetIndex(e *vmEntry) error {
	if e.vm.NetIndex != 0 {
		return nil
	}
	// 管理外の名前空間が保持するアドレス含む
	used := hostNetIndexes()
	m.mu.Lock()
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

// ホストのインタフェースに設定済みのindex
func hostNetIndexes() map[int]bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return map[int]bool{}
	}
	return netIndexesOf(addrs)
}

func netIndexesOf(addrs []net.Addr) map[int]bool {
	used := map[int]bool{}
	base := linkNet.Addr().As4()
	b0 := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipn.IP)
		if !ok || !linkNet.Contains(ip.Unmap()) {
			continue
		}
		b := ip.Unmap().As4()
		n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
		used[int((n-b0)/4)] = true
	}
	return used
}

// 削除処理と起動処理の競合等で残った名前空間
func (m *Manager) pruneNetns() {
	entries, err := os.ReadDir("/run/netns")
	if err != nil {
		return
	}
	for _, ent := range entries {
		id, ok := strings.CutPrefix(ent.Name(), "sbx-")
		if !ok || !validID("vm", "vm-"+id) {
			continue
		}
		m.mu.Lock()
		_, known := m.vms["vm-"+id]
		m.mu.Unlock()
		if known {
			continue
		}
		m.log.Info("removing leftover network namespace", "netns", ent.Name())
		if err := run("ip", "netns", "del", ent.Name()); err != nil {
			m.log.Error("delete network namespace", "netns", ent.Name(), "err", err)
		}
	}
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
		// 既存の名前空間へ規則を再適用
		if err := applyNetnsRules(nw, ns, e.vm.NetIndex); err != nil {
			return fmt.Errorf("update network rules for %s: %w", e.vm.ID, err)
		}
		m.registerEgress(e)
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
		return applyNetnsRules(nw, ns, e.vm.NetIndex)
	}()
	if err != nil {
		m.teardownNetwork(e)
		return fmt.Errorf("setup network for %s: %w", e.vm.ID, err)
	}
	m.registerEgress(e)
	return nil
}

// HTTP, HTTPS, DNSはegressプロキシへ転送, 他はDNS連動のセットで許可
func applyNetnsRules(nw *ImageNetwork, ns string, index int) error {
	tapHost, err := netip.ParsePrefix(nw.HostAddress)
	if err != nil {
		return fmt.Errorf("invalid tap host address %q: %w", nw.HostAddress, err)
	}
	host, _ := linkAddrs(index)
	return runInput(fmt.Sprintf(`table ip %[1]s
delete table ip %[1]s
table ip %[1]s {
  set %[2]s {
    type ipv4_addr . inet_proto . inet_service
    flags interval,timeout
  }
  set %[10]s {
    type ipv4_addr . icmp_type
    flags interval,timeout
  }
  chain %[11]s {
  }
  chain %[12]s {
    limit rate 20/second burst 40 packets log prefix "%[16]s" group %[13]d snaplen %[14]d
    accept
  }
  chain denied {
    limit rate 20/second burst 40 packets log prefix "%[17]s" group %[13]d snaplen %[14]d
    meta l4proto tcp reject with tcp reset
    reject with icmp type admin-prohibited
  }
  chain blocked {
    limit rate 20/second burst 40 packets log prefix "%[18]s" group %[13]d snaplen %[14]d
    meta l4proto tcp reject with tcp reset
    reject with icmp type admin-prohibited
  }
  chain prerouting {
    type nat hook prerouting priority dstnat; policy accept;
    iifname "%[3]s" tcp dport 80 dnat to %[5]s:%[7]d
    iifname "%[3]s" tcp dport 443 dnat to %[5]s:%[8]d
    iifname "%[3]s" ip daddr %[6]s udp dport 53 dnat to %[5]s:%[9]d
    iifname "%[3]s" ip daddr %[6]s tcp dport 53 dnat to %[5]s:%[9]d
  }
  chain forward {
    type filter hook forward priority filter; policy drop;
    ct state established,related accept
    iifname "%[3]s" oifname "%[4]s" ct status dnat accept
    iifname "%[3]s" ip daddr { %[15]s } goto blocked
    iifname "%[3]s" oifname "%[4]s" jump %[11]s
    iifname "%[3]s" oifname "%[4]s" ip daddr . meta l4proto . th dport @%[2]s goto %[12]s
    iifname "%[3]s" oifname "%[4]s" ip daddr . icmp type @%[10]s goto %[12]s
    iifname "%[3]s" goto denied
  }
  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "%[4]s" masquerade
  }
}
`, egress.NetnsTable, egress.L4AllowSet, nw.Tap, nsVeth, host, tapHost.Addr(), egress.HTTPPort, egress.HTTPSPort, egress.DNSPort, egress.ICMPAllowSet, egress.StaticChain,
		egress.AllowedChain, egress.NFLogGroup, egress.NFLogSnaplen, blockedPrefixes(), egress.NFLogAllow, egress.NFLogDeny, egress.NFLogBlocked), "ip", "netns", "exec", ns, "nft", "-f", "-")
}

func (m *Manager) egressNetwork(e *vmEntry) egress.VMNetwork {
	host, peer := linkAddrs(e.vm.NetIndex)
	return egress.VMNetwork{HostAddr: host, PeerAddr: peer, Netns: netnsName(e.vm.ID), LogFile: filepath.Join(e.dir, egressLogFile)}
}

func (m *Manager) registerEgress(e *vmEntry) {
	if m.opts.Egress != nil && e.vm.NetIndex != 0 {
		m.opts.Egress.RegisterVM(e.vm.ID, m.egressNetwork(e))
	}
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

func blockedPrefixes() string {
	out := make([]string, len(egress.BlockedPrefixes))
	for i, p := range egress.BlockedPrefixes {
		out[i] = p.String()
	}
	return strings.Join(out, ", ")
}
