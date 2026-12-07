package egress

import (
	"errors"
	"net/netip"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

type dnsAddr struct {
	Addr netip.Addr
	TTL  time.Duration
}

// 質問1件の問い合わせのみ対象
func parseDNSQuery(msg []byte) (dnsmessage.Message, string, error) {
	var m dnsmessage.Message
	if err := m.Unpack(msg); err != nil {
		return m, "", err
	}
	if m.Header.Response || len(m.Questions) != 1 {
		return m, "", errors.New("dns message is not a query with one question")
	}
	return m, NormalizeHost(m.Questions[0].Name.String()), nil
}

// 質問部のみ残した応答
func dnsErrorResponse(query dnsmessage.Message, rcode dnsmessage.RCode) ([]byte, error) {
	query.Header.Response = true
	query.Header.RecursionAvailable = true
	query.Header.Authoritative = false
	query.Header.RCode = rcode
	query.Answers, query.Authorities, query.Additionals = nil, nil, nil
	return query.Pack()
}

// CNAMEの別名分を含むAレコード
func parseDNSAddrs(msg []byte) ([]dnsAddr, error) {
	var m dnsmessage.Message
	if err := m.Unpack(msg); err != nil {
		return nil, err
	}
	var out []dnsAddr
	for _, a := range m.Answers {
		if r, ok := a.Body.(*dnsmessage.AResource); ok {
			out = append(out, dnsAddr{Addr: netip.AddrFrom4(r.A), TTL: time.Duration(a.Header.TTL) * time.Second})
		}
	}
	return out, nil
}
