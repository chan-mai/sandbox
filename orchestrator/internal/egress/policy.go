// VMごとのegress制御, クレデンシャル付与
package egress

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path"
	"regexp"
	"slices"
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
}

type Rule struct {
	// 完全一致, *.で始まるサブドメイン, *で全ホスト
	Host    string   `json:"host"`
	Methods []string `json:"methods,omitempty"`
	// *は1セグメント, **は0個以上のセグメント
	Path       string   `json:"path,omitempty"`
	GraphQL    *GraphQL `json:"graphql,omitempty"`
	Credential string   `json:"credential,omitempty"`
	// 53, 80, 443番以外のTCP中継, 他の条件と併用不可
	Ports []int `json:"ports,omitempty"`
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
	if len(r.Ports) > 0 {
		if len(r.Methods) > 0 || r.Path != "" || r.GraphQL != nil || r.Credential != "" {
			return invalid("ports cannot be combined with methods, path, graphql or credential")
		}
		if r.Host == "*" {
			return invalid(`ports require a host other than "*"`)
		}
		for _, port := range r.Ports {
			if port < 1 || port > 65535 || port == 53 || port == 80 || port == 443 {
				return invalid("port %d is not allowed, use 1-65535 except 53, 80 and 443", port)
			}
		}
		return nil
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
	default:
		return pattern == host
	}
}

func (r *Rule) inspects() bool {
	return len(r.Methods) > 0 || r.Path != "" || r.GraphQL != nil || r.Credential != ""
}

func (p *Policy) TLSMode(host string) Mode {
	mode := ModeDeny
	for i := range p.Rules {
		r := &p.Rules[i]
		if len(r.Ports) > 0 || !hostMatch(r.Host, host) {
			continue
		}
		if r.inspects() {
			return ModeInspect
		}
		mode = ModeSplice
	}
	return mode
}

func (p *Policy) AllowsName(name string) bool {
	return slices.ContainsFunc(p.Rules, func(r Rule) bool { return hostMatch(r.Host, name) })
}

// DNS応答のアドレスへの許可ポート
func (p *Policy) TCPPorts(name string) []int {
	var out []int
	for _, r := range p.Rules {
		if len(r.Ports) > 0 && hostMatch(r.Host, name) {
			out = append(out, r.Ports...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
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

// 先頭から最初に一致した規則
func (p *Policy) Match(req Request) (*Rule, bool) {
	var ops []Operation
	var opsErr error
	parsed := false
	for i := range p.Rules {
		r := &p.Rules[i]
		if len(r.Ports) > 0 || !hostMatch(r.Host, req.Host) {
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
			if opsErr != nil || !r.GraphQL.allows(ops) {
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
		op, err := SelectOperation(q.Get("query"), q.Get("operationName"))
		if err != nil {
			return nil, err
		}
		return []Operation{op}, nil
	}
	if r.Method != http.MethodPost || r.Body == nil {
		return nil, errors.New("graphql request must be GET or POST")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxGraphQLBody+1))
	r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if len(body) > maxGraphQLBody {
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
		return nil, errors.New("graphql request body is too large")
	}
	type payload struct {
		Query         string `json:"query"`
		OperationName string `json:"operationName"`
	}
	var batch []payload
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return nil, err
		}
	} else {
		var one payload
		if err := json.Unmarshal(trimmed, &one); err != nil {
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
