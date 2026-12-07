package egress

import (
	"errors"
	"net/netip"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// SNIなしTLSの宛先, DNAT前のアドレスをVM名前空間のconntrackから取得
func originalDst(nsName string, remote netip.AddrPort) (netip.Addr, error) {
	ns, err := netns.GetFromName(nsName)
	if err != nil {
		return netip.Addr{}, err
	}
	defer ns.Close()
	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		return netip.Addr{}, err
	}
	defer h.Close()
	flows, err := h.ConntrackTableList(netlink.ConntrackTable, netlink.FAMILY_V4)
	if err != nil {
		return netip.Addr{}, err
	}
	// 応答方向の宛先はmasquerade後の接続元
	for _, f := range flows {
		dst, ok := netip.AddrFromSlice(f.Reverse.DstIP)
		if f.Forward.Protocol != unix.IPPROTO_TCP || !ok || dst.Unmap() != remote.Addr().Unmap() || f.Reverse.DstPort != remote.Port() {
			continue
		}
		if a, ok := netip.AddrFromSlice(f.Forward.DstIP); ok {
			return a.Unmap(), nil
		}
	}
	return netip.Addr{}, errors.New("conntrack entry not found")
}
