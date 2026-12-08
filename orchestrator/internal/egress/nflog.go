package egress

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/florianl/go-nflog/v2"
	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"github.com/mdlayher/netlink"
	"github.com/vishvananda/netns"
)

// network.goのnftablesのlog文と一致
const (
	NFLogGroup   = 100
	NFLogSnaplen = 128
	NFLogAllow   = "allow"
	NFLogDeny    = "deny"
	NFLogBlocked = "blocked"
	NFLogRule    = "rule"
)

type closerFunc func()

func (f closerFunc) Close() error {
	f()
	return nil
}

// 名前空間の作成前と再作成後も再接続
func (v *vmProxy) watchNFLog(ctx context.Context) {
	cur := netns.None()
	var stop func()
	defer func() {
		if stop != nil {
			stop()
		}
		cur.Close()
	}()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		ns, err := netns.GetFromName(v.net.Netns)
		switch {
		case err != nil:
		case cur.IsOpen() && ns.Equal(cur):
			ns.Close()
		default:
			if stop != nil {
				stop()
				stop = nil
			}
			cur.Close()
			cur = ns
			if stop, err = v.openNFLog(ctx, int(ns)); err != nil {
				v.p.log.Error("open nflog", "vm", v.id, "err", err)
				cur.Close()
				cur = netns.None()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (v *vmProxy) openNFLog(ctx context.Context, nsFD int) (func(), error) {
	nf, err := nflog.Open(&nflog.Config{NetNS: nsFD, Group: NFLogGroup, Copymode: nflog.CopyPacket, Bufsize: NFLogSnaplen})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	err = nf.RegisterWithErrorFunc(ctx, func(a nflog.Attribute) int {
		if a.Prefix != nil && a.Payload != nil {
			if e, ok := parseNFLog(*a.Prefix, *a.Payload); ok {
				v.log.write(e)
			}
		}
		return 0
	}, func(err error) int {
		var opErr *netlink.OpError
		if ctx.Err() == nil && errors.As(err, &opErr) && (opErr.Timeout() || opErr.Temporary()) {
			return 0
		}
		return 1
	})
	if err != nil {
		cancel()
		nf.Close()
		return nil, err
	}
	return func() {
		cancel()
		nf.Close()
	}, nil
}

// prefixは判定, payloadはIPv4ヘッダ以降
func parseNFLog(prefix string, payload []byte) (LogEntry, bool) {
	pkt := gopacket.NewPacket(payload, layers.LayerTypeIPv4, gopacket.DecodeOptions{Lazy: true, NoCopy: true})
	ip, ok := pkt.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	if !ok {
		return LogEntry{}, false
	}
	e := LogEntry{Host: ip.DstIP.String(), Decision: "deny"}
	switch prefix {
	case NFLogAllow:
		e.Decision = "allow"
	case NFLogDeny:
		e.Reason = "no matching rule"
	case NFLogBlocked:
		e.Reason = "destination address is not allowed"
	case NFLogRule:
		e.Reason = "denied by rule"
	default:
		return LogEntry{}, false
	}
	switch l := pkt.Layer(ip.NextLayerType()).(type) {
	case *layers.TCP:
		e.Protocol, e.Port = ProtoTCP, int(l.DstPort)
	case *layers.UDP:
		e.Protocol, e.Port = ProtoUDP, int(l.DstPort)
	case *layers.ICMPv4:
		e.Protocol, e.Method = ProtoICMP, icmpTypeName(l.TypeCode.Type())
	default:
		e.Protocol = ip.Protocol.String()
	}
	return e, true
}

func icmpTypeName(t uint8) string {
	for name, n := range icmpTypes {
		if n == int(t) {
			return name
		}
	}
	return strconv.Itoa(int(t))
}
