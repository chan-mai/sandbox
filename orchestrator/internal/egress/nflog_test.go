package egress

import (
	"net"
	"testing"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
)

func packet(t *testing.T, l4 ...gopacket.SerializableLayer) []byte {
	t.Helper()
	ip := &layers.IPv4{Version: 4, IHL: 5, TTL: 64, SrcIP: net.IPv4(172, 16, 0, 2), DstIP: net.IPv4(1, 1, 1, 1)}
	switch l := l4[0].(type) {
	case *layers.TCP:
		ip.Protocol = layers.IPProtocolTCP
		l.SetNetworkLayerForChecksum(ip)
	case *layers.UDP:
		ip.Protocol = layers.IPProtocolUDP
		l.SetNetworkLayerForChecksum(ip)
	case *layers.ICMPv4:
		ip.Protocol = layers.IPProtocolICMPv4
	}
	buf := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buf, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, append([]gopacket.SerializableLayer{ip}, l4...)...); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseNFLog(t *testing.T) {
	for _, c := range []struct {
		prefix  string
		payload []byte
		want    LogEntry
	}{
		{NFLogDeny, packet(t, &layers.ICMPv4{TypeCode: layers.CreateICMPv4TypeCode(8, 0)}, gopacket.Payload("ping")), LogEntry{Protocol: "icmp", Host: "1.1.1.1", Method: "echo-request", Decision: "deny", Reason: "no matching rule"}},
		{NFLogAllow, packet(t, &layers.TCP{SrcPort: 40000, DstPort: 22, SYN: true}), LogEntry{Protocol: "tcp", Host: "1.1.1.1", Port: 22, Decision: "allow"}},
		{NFLogBlocked, packet(t, &layers.UDP{SrcPort: 40000, DstPort: 123}), LogEntry{Protocol: "udp", Host: "1.1.1.1", Port: 123, Decision: "deny", Reason: "destination address is not allowed"}},
		{NFLogRule, packet(t, &layers.TCP{SrcPort: 40000, DstPort: 22, SYN: true}), LogEntry{Protocol: "tcp", Host: "1.1.1.1", Port: 22, Decision: "deny", Reason: "denied by rule"}},
	} {
		got, ok := parseNFLog(c.prefix, c.payload)
		if !ok || got != c.want {
			t.Errorf("%s: %+v, want %+v", c.prefix, got, c.want)
		}
	}
	if _, ok := parseNFLog("other", packet(t, &layers.UDP{DstPort: 1})); ok {
		t.Error("unknown prefix")
	}
}
