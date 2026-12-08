// VMごとのegress制御, クレデンシャル付与
package egress

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	maxRules           = 256
	maxCredentials     = 64
	maxCredentialValue = 16 << 10
)

type Policy struct {
	Rules       []Rule                `json:"rules"`
	Credentials map[string]Credential `json:"credentials,omitempty"`

	// nftablesのセット名の世代
	gen uint64
}

type Rule struct {
	// 完全一致, *.で始まるサブドメイン, *で全ホスト, IPv4アドレス, CIDR
	Host    string   `json:"host"`
	Methods []string `json:"methods,omitempty"`
	// *は1セグメント, **は0個以上のセグメント
	Path       string   `json:"path,omitempty"`
	GraphQL    *GraphQL `json:"graphql,omitempty"`
	Credential string   `json:"credential,omitempty"`
	// 省略時はhttp, https両方, portsのみ指定時はtcp
	Protocol string `json:"protocol,omitempty"`
	// tcp, udpの宛先ポート
	Ports []PortRange `json:"ports,omitempty"`
	// icmpのみ, 省略時は全タイプ
	ICMPTypes []string `json:"icmp_types,omitempty"`
	// 省略時はallow
	Action string `json:"action,omitempty"`
}

const (
	ActionAllow = "allow"
	ActionDeny  = "deny"
)

const (
	ProtoHTTP  = "http"
	ProtoHTTPS = "https"
	ProtoTCP   = "tcp"
	ProtoUDP   = "udp"
	ProtoICMP  = "icmp"
)

// nftのicmp_type名
var icmpTypes = map[string]int{
	"echo-reply":              0,
	"destination-unreachable": 3,
	"source-quench":           4,
	"redirect":                5,
	"echo-request":            8,
	"router-advertisement":    9,
	"router-solicitation":     10,
	"time-exceeded":           11,
	"parameter-problem":       12,
	"timestamp-request":       13,
	"timestamp-reply":         14,
	"info-request":            15,
	"info-reply":              16,
	"address-mask-request":    17,
	"address-mask-reply":      18,
}

// egressプロキシ経由の通信, QUICとの重複を除外
var reservedPorts = map[string][]int{ProtoTCP: {53, 80, 443}, ProtoUDP: {53, 443}}

// JSONは数値または"開始-終了"
type PortRange struct{ Lo, Hi int }

func (r PortRange) String() string {
	if r.Lo == r.Hi {
		return strconv.Itoa(r.Lo)
	}
	return fmt.Sprintf("%d-%d", r.Lo, r.Hi)
}

func (r PortRange) MarshalJSON() ([]byte, error) {
	if r.Lo == r.Hi {
		return json.Marshal(r.Lo)
	}
	return json.Marshal(r.String())
}

func (r *PortRange) UnmarshalJSON(b []byte) error {
	var n int
	if err := json.Unmarshal(b, &n); err == nil {
		r.Lo, r.Hi = n, n
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("port must be a number or a range string such as \"60000-60100\"")
	}
	lo, hi, found := strings.Cut(s, "-")
	a, err1 := strconv.Atoi(lo)
	b2, err2 := a, error(nil)
	if found {
		b2, err2 = strconv.Atoi(hi)
	}
	if err1 != nil || err2 != nil {
		return fmt.Errorf("invalid port range %q", s)
	}
	r.Lo, r.Hi = a, b2
	return nil
}

type GraphQL struct {
	Operations []string `json:"operations,omitempty"`
	Names      []string `json:"names,omitempty"`
}

type Credential struct {
	Header string `json:"header"`
	Value  string `json:"value"`
}

type Mode int

const (
	ModeDeny Mode = iota
	// TLS非復号でTCP中継
	ModeSplice
	// TLS復号, 要求単位で判定
	ModeInspect
)

var (
	ErrInvalid      = errors.New("invalid egress policy")
	labelRegexp     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	tokenRegexp     = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
	nameRegexp      = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)
	reservedHeaders = []string{"Host", "Connection", "Content-Length", "Transfer-Encoding", "Upgrade", "Te", "Trailer", "Keep-Alive", "Proxy-Connection"}
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

func ParsePolicy(data []byte) (*Policy, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p Policy
	if err := dec.Decode(&p); err != nil {
		return nil, invalid("%v", err)
	}
	if dec.More() {
		return nil, invalid("trailing data")
	}
	if err := p.normalize(); err != nil {
		return nil, err
	}
	return &p, nil
}

func (p *Policy) normalize() error {
	if len(p.Rules) > maxRules {
		return invalid("at most %d rules are allowed", maxRules)
	}
	if len(p.Credentials) > maxCredentials {
		return invalid("at most %d credentials are allowed", maxCredentials)
	}
	for name, c := range p.Credentials {
		if !tokenRegexp.MatchString(c.Header) {
			return invalid("credential %q: invalid header name %q", name, c.Header)
		}
		c.Header = http.CanonicalHeaderKey(c.Header)
		if slices.Contains(reservedHeaders, c.Header) {
			return invalid("credential %q: header %s cannot be set", name, c.Header)
		}
		if c.Value == "" || len(c.Value) > maxCredentialValue || strings.ContainsAny(c.Value, "\r\n\x00") {
			return invalid("credential %q: value must be 1-%d bytes without CR, LF or NUL", name, maxCredentialValue)
		}
		p.Credentials[name] = c
	}
	for i := range p.Rules {
		if err := p.normalizeRule(&p.Rules[i]); err != nil {
			return invalid("rules[%d]: %s", i, strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
		}
	}
	return nil
}

func (p *Policy) normalizeRule(r *Rule) error {
	host, err := normalizeHostPattern(r.Host)
	if err != nil {
		return err
	}
	r.Host = host
	switch {
	case r.Action != "" && r.Action != ActionAllow && r.Action != ActionDeny:
		return invalid("unknown action %q, use allow or deny", r.Action)
	case r.denies() && r.Credential != "":
		return invalid("action deny cannot have credential")
	}
	if r.Protocol == "" && len(r.Ports) > 0 {
		r.Protocol = ProtoTCP
	}
	switch {
	case r.network():
		return normalizeNetworkRule(r)
	case r.Protocol != "" && r.Protocol != ProtoHTTP && r.Protocol != ProtoHTTPS:
		return invalid("unknown protocol %q, use http, https, tcp, udp or icmp", r.Protocol)
	case len(r.Ports) > 0:
		return invalid("protocol %s cannot have ports", r.Protocol)
	case len(r.ICMPTypes) > 0:
		return invalid("icmp_types requires protocol icmp")
	case r.Protocol == ProtoHTTP && r.Credential != "":
		return invalid("credential requires protocol https")
	}
	for j, m := range r.Methods {
		if !tokenRegexp.MatchString(m) {
			return invalid("invalid method %q", m)
		}
		r.Methods[j] = strings.ToUpper(m)
	}
	if r.Path != "" {
		if !strings.HasPrefix(r.Path, "/") {
			return invalid("path must start with /")
		}
		for seg := range strings.SplitSeq(r.Path[1:], "/") {
			if _, err := path.Match(seg, ""); err != nil {
				return invalid("invalid path pattern %q", r.Path)
			}
		}
	}
	if g := r.GraphQL; g != nil {
		for _, op := range g.Operations {
			if op != "query" && op != "mutation" && op != "subscription" {
				return invalid("graphql operation must be query, mutation or subscription, got %q", op)
			}
		}
		for _, n := range g.Names {
			if !nameRegexp.MatchString(n) {
				return invalid("invalid graphql operation name %q", n)
			}
		}
	}
	if r.Credential != "" {
		if _, ok := p.Credentials[r.Credential]; !ok {
			return invalid("credential %q is not defined", r.Credential)
		}
	}
	return nil
}

func normalizeHostPattern(h string) (string, error) {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if h == "*" {
		return h, nil
	}
	if a, err := netip.ParseAddr(h); err == nil && a.Is4() {
		return h, nil
	}
	if strings.Contains(h, "/") {
		pfx, err := netip.ParsePrefix(h)
		if err != nil || !pfx.Addr().Is4() {
			return "", invalid("invalid host %q", h)
		}
		return pfx.Masked().String(), nil
	}
	name := strings.TrimPrefix(h, "*.")
	labels := strings.Split(name, ".")
	if name == "" || len(name) > 253 {
		return "", invalid("invalid host %q", h)
	}
	for _, l := range labels {
		if !labelRegexp.MatchString(l) {
			return "", invalid("invalid host %q", h)
		}
	}
	return h, nil
}

func NormalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

func hostMatch(pattern, host string) bool {
	switch {
	case pattern == "*":
		return host != ""
	case strings.HasPrefix(pattern, "*."):
		return strings.HasSuffix(host, pattern[1:]) && len(host) > len(pattern)-1
	case strings.Contains(pattern, "/"):
		pfx, err1 := netip.ParsePrefix(pattern)
		a, err2 := netip.ParseAddr(host)
		return err1 == nil && err2 == nil && pfx.Contains(a)
	default:
		return pattern == host
	}
}

func normalizeNetworkRule(r *Rule) error {
	if len(r.Methods) > 0 || r.Path != "" || r.GraphQL != nil || r.Credential != "" {
		return invalid("protocol %s cannot be combined with methods, path, graphql or credential", r.Protocol)
	}
	if len(r.ICMPTypes) > 0 && r.Protocol != ProtoICMP {
		return invalid("icmp_types requires protocol icmp")
	}
	switch r.Protocol {
	case ProtoICMP:
		if len(r.Ports) > 0 {
			return invalid("protocol icmp cannot have ports")
		}
		for _, t := range r.ICMPTypes {
			if _, ok := icmpTypes[t]; !ok {
				return invalid("unknown icmp type %q", t)
			}
		}
		return nil
	case ProtoTCP, ProtoUDP:
		if len(r.Ports) == 0 {
			return invalid("protocol %s requires ports", r.Protocol)
		}
	}
	for _, pr := range r.Ports {
		if pr.Lo < 1 || pr.Hi > 65535 || pr.Lo > pr.Hi {
			return invalid("invalid port range %s, use 1-65535", pr)
		}
		for _, reserved := range reservedPorts[r.Protocol] {
			if pr.Lo <= reserved && reserved <= pr.Hi {
				return invalid("%s port %d is not allowed", r.Protocol, reserved)
			}
		}
	}
	return nil
}

// egressプロキシを経ずnftablesで判定
func (r *Rule) network() bool {
	return r.Protocol == ProtoTCP || r.Protocol == ProtoUDP || r.Protocol == ProtoICMP
}

func (r *Rule) inspects() bool {
	return len(r.Methods) > 0 || r.Path != "" || r.GraphQL != nil || r.Credential != ""
}

func (r *Rule) denies() bool {
	return r.Action == ActionDeny
}

// 全プロトコルの拒否
func (r *Rule) blocksAll() bool {
	return r.denies() && r.Protocol == "" && !r.inspects()
}

// nftablesのチェインへ登録する規則
func (r *Rule) filtered() bool {
	return r.network() || r.blocksAll()
}

func (p *Policy) TLSMode(host string) Mode {
	mode := ModeDeny
	for i := range p.Rules {
		r := &p.Rules[i]
		if r.network() || r.Protocol == ProtoHTTP || !hostMatch(r.Host, host) {
			continue
		}
		if r.inspects() {
			return ModeInspect
		}
		if r.denies() {
			return mode
		}
		mode = ModeSplice
	}
	return mode
}

// 先頭から最初に一致した規則で判定, 条件付き拒否は対象外
func (p *Policy) AllowsName(name string) bool {
	for i := range p.Rules {
		r := &p.Rules[i]
		if !hostMatch(r.Host, name) {
			continue
		}
		if r.blocksAll() {
			return false
		}
		if !r.denies() {
			return true
		}
	}
	return false
}

// DNS応答のアドレスを登録するセット
func (p *Policy) NameSets(name string) []string {
	var out []string
	for i := range p.Rules {
		r := &p.Rules[i]
		if _, static := r.staticPrefix(); r.filtered() && !static && hostMatch(r.Host, name) {
			out = append(out, p.setName(i))
		}
	}
	return out
}

func (p *Policy) setName(i int) string {
	return fmt.Sprintf("p%d_r%d", p.gen, i)
}

// *, IPv4アドレス, CIDRの宛先
func (r *Rule) staticPrefix() (netip.Prefix, bool) {
	if r.Host == "*" {
		return netip.PrefixFrom(netip.IPv4Unspecified(), 0), true
	}
	if a, err := netip.ParseAddr(r.Host); err == nil {
		return netip.PrefixFrom(a, 32), true
	}
	pfx, err := netip.ParsePrefix(r.Host)
	return pfx, err == nil
}

// nftablesのプロトコル, ポート条件
func (r *Rule) nftMatch() string {
	var ranges []PortRange
	switch r.Protocol {
	case ProtoTCP, ProtoUDP:
		ranges = r.Ports
	case ProtoICMP:
		if len(r.ICMPTypes) == 0 {
			return " meta l4proto icmp"
		}
		for _, t := range r.ICMPTypes {
			ranges = append(ranges, PortRange{icmpTypes[t], icmpTypes[t]})
		}
	default:
		return ""
	}
	var vals []string
	for _, pr := range mergeRanges(ranges) {
		vals = append(vals, pr.String())
	}
	if r.Protocol == ProtoICMP {
		return fmt.Sprintf(" icmp type { %s }", strings.Join(vals, ", "))
	}
	return fmt.Sprintf(" meta l4proto %s th dport { %s }", r.Protocol, strings.Join(vals, ", "))
}

// 区間セットは重複不可のため結合
func mergeRanges(in []PortRange) []PortRange {
	rs := slices.Clone(in)
	slices.SortFunc(rs, func(a, b PortRange) int { return a.Lo - b.Lo })
	var out []PortRange
	for _, r := range rs {
		if n := len(out); n > 0 && r.Lo <= out[n-1].Hi+1 {
			out[n-1].Hi = max(out[n-1].Hi, r.Hi)
			continue
		}
		out = append(out, r)
	}
	return out
}

type Request struct {
	Host   string
	Method string
	Path   string
	// TLS復号した要求のみクレデンシャル付与
	Secure bool
	// GraphQL条件の判定時のみ呼出し
	GraphQL func() ([]Operation, error)
}

// 先頭から最初に一致した規則, 拒否の規則を含む
func (p *Policy) Match(req Request) (*Rule, bool) {
	var ops []Operation
	var opsErr error
	parsed := false
	for i := range p.Rules {
		r := &p.Rules[i]
		if r.network() || !hostMatch(r.Host, req.Host) {
			continue
		}
		if r.Protocol == ProtoHTTPS && !req.Secure || r.Protocol == ProtoHTTP && req.Secure {
			continue
		}
		if r.Credential != "" && !req.Secure {
			continue
		}
		if len(r.Methods) > 0 && !slices.Contains(r.Methods, req.Method) {
			continue
		}
		if r.Path != "" && !pathMatch(r.Path, req.Path) {
			continue
		}
		if r.GraphQL != nil {
			if !parsed {
				parsed = true
				if req.GraphQL == nil {
					opsErr = errors.New("no graphql request")
				} else {
					ops, opsErr = req.GraphQL()
				}
			}
			// 拒否は解析失敗時, 一部操作の一致時に適用
			switch {
			case r.denies() && (opsErr != nil || r.GraphQL.matchesAny(ops)):
			case opsErr != nil || r.denies() || !r.GraphQL.allows(ops):
				continue
			}
		}
		return r, true
	}
	return nil, false
}

func (p *Policy) NeedsGraphQL(host string) bool {
	return slices.ContainsFunc(p.Rules, func(r Rule) bool { return r.GraphQL != nil && hostMatch(r.Host, host) })
}

func (p *Policy) Credential(name string) (Credential, bool) {
	c, ok := p.Credentials[name]
	return c, ok
}

// バッチ要求は全操作の一致時のみ
func (g *GraphQL) allows(ops []Operation) bool {
	if len(ops) == 0 {
		return false
	}
	for _, op := range ops {
		if len(g.Operations) > 0 && !slices.Contains(g.Operations, op.Type) {
			return false
		}
		if len(g.Names) > 0 && !slices.Contains(g.Names, op.Name) {
			return false
		}
	}
	return true
}

func (g *GraphQL) matchesAny(ops []Operation) bool {
	return slices.ContainsFunc(ops, func(op Operation) bool { return g.allows([]Operation{op}) })
}

func pathMatch(pattern, p string) bool {
	return segmentsMatch(strings.Split(pattern[1:], "/"), strings.Split(strings.TrimPrefix(p, "/"), "/"))
}

func segmentsMatch(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if segmentsMatch(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], segs[0]); !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// エンコードした区切り文字, 相対セグメントによる迂回防止
func CleanRequestPath(escaped, decoded string) bool {
	lower := strings.ToLower(escaped)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(decoded, "\\") {
		return false
	}
	if decoded == "" || decoded[0] != '/' {
		return false
	}
	trimmed := strings.TrimSuffix(decoded, "/")
	if trimmed == "" {
		return true
	}
	return path.Clean(trimmed) == trimmed
}

const maxGraphQLBody = 1 << 20

// 読込後に本文を復元
func GraphQLOperations(r *http.Request) ([]Operation, error) {
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		if len(q["query"]) > 1 || len(q["operationName"]) > 1 {
			return nil, errors.New("duplicate graphql query parameter")
		}
		op, err := SelectOperation(q.Get("query"), q.Get("operationName"))
		if err != nil {
			return nil, err
		}
		return []Operation{op}, nil
	}
	if r.Method != http.MethodPost || r.Body == nil {
		return nil, errors.New("graphql request must be GET or POST")
	}
	orig := r.Body
	body, err := io.ReadAll(io.LimitReader(orig, maxGraphQLBody+1))
	if err == nil && len(body) > maxGraphQLBody {
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(body), orig), orig}
		return nil, errors.New("graphql request body is too large")
	}
	orig.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// キー完全一致, 重複キーはエラー
	type payload struct {
		Query         string `json:"query"`
		OperationName string `json:"operationName"`
	}
	var batch []payload
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := jsonv2.Unmarshal(trimmed, &batch); err != nil {
			return nil, err
		}
	} else {
		var one payload
		if err := jsonv2.Unmarshal(trimmed, &one); err != nil {
			return nil, err
		}
		batch = []payload{one}
	}
	ops := make([]Operation, 0, len(batch))
	for _, b := range batch {
		op, err := SelectOperation(b.Query, b.OperationName)
		if err != nil {
			return nil, err
		}
		ops = append(ops, op)
	}
	return ops, nil
}
