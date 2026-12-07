package egress

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

const examplePolicy = `{
  "rules": [
    { "host": "api.github.com", "methods": ["GET"], "credential": "github" },
    { "host": "api.github.com", "methods": ["POST", "PATCH", "PUT", "DELETE"], "path": "/repos/my-org/**", "credential": "github" },
    { "host": "api.github.com", "path": "/graphql", "graphql": { "operations": ["query"] }, "credential": "github" },
    { "host": "registry.npmjs.org" },
    { "host": "*.pypi.org" },
    { "host": "db.example.com", "ports": [5432, "6000-6010"] },
    { "host": "time.example.com", "protocol": "udp", "ports": [123] },
    { "host": "time.example.com", "protocol": "icmp" }
  ],
  "credentials": {
    "github": { "header": "authorization", "value": "Bearer secret" }
  }
}`

func mustPolicy(t *testing.T, s string) *Policy {
	t.Helper()
	p, err := ParsePolicy([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func gqlBody(body string) func() ([]Operation, error) {
	return func() ([]Operation, error) {
		r := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(body))
		return GraphQLOperations(r)
	}
}

func TestPolicyMatch(t *testing.T) {
	p := mustPolicy(t, examplePolicy)
	if c, _ := p.Credential("github"); c.Header != "Authorization" {
		t.Errorf("header not canonicalized: %q", c.Header)
	}
	cases := []struct {
		name string
		req  Request
		cred string
		ok   bool
	}{
		{"read any repo", Request{Host: "api.github.com", Method: "GET", Path: "/repos/other/x", Secure: true}, "github", true},
		{"write own org", Request{Host: "api.github.com", Method: "POST", Path: "/repos/my-org/x/issues", Secure: true}, "github", true},
		{"write other org", Request{Host: "api.github.com", Method: "POST", Path: "/repos/other/x/issues", Secure: true}, "", false},
		{"prefix of org name", Request{Host: "api.github.com", Method: "POST", Path: "/repos/my-org-evil/x", Secure: true}, "", false},
		{"graphql query", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`{"query":"query { viewer { login } }"}`)}, "github", true},
		{"graphql shorthand", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`{"query":"{ viewer { login } }"}`)}, "github", true},
		{"graphql mutation", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`{"query":"mutation { addStar(input:{}) { clientMutationId } }"}`)}, "", false},
		{"graphql batch with mutation", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`[{"query":"{ a }"},{"query":"mutation M { b }"}]`)}, "", false},
		{"graphql invalid", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`{"query":"mutation {"}`)}, "", false},
		{"credential needs tls", Request{Host: "api.github.com", Method: "GET", Path: "/", Secure: false}, "", false},
		{"host only rule", Request{Host: "registry.npmjs.org", Method: "PUT", Path: "/x", Secure: false}, "", true},
		{"wildcard subdomain", Request{Host: "files.pypi.org", Method: "GET", Path: "/"}, "", true},
		{"wildcard excludes apex", Request{Host: "pypi.org", Method: "GET", Path: "/"}, "", false},
		{"ports rule is not http", Request{Host: "db.example.com", Method: "GET", Path: "/"}, "", false},
		{"unknown host", Request{Host: "example.com", Method: "GET", Path: "/"}, "", false},
	}
	for _, c := range cases {
		r, ok := p.Match(c.req)
		if ok != c.ok || ok && r.Credential != c.cred {
			t.Errorf("%s: ok=%v rule=%+v", c.name, ok, r)
		}
	}
}

func TestPolicyModes(t *testing.T) {
	p := mustPolicy(t, examplePolicy)
	for host, want := range map[string]Mode{
		"api.github.com":     ModeInspect,
		"registry.npmjs.org": ModeSplice,
		"files.pypi.org":     ModeSplice,
		"db.example.com":     ModeDeny,
		"example.com":        ModeDeny,
	} {
		if got := p.TLSMode(host); got != want {
			t.Errorf("%s: mode %v, want %v", host, got, want)
		}
	}
	if !p.AllowsName("db.example.com") || p.AllowsName("example.com") {
		t.Error("AllowsName")
	}
	if got := p.Grants("db.example.com"); len(got) != 1 || got[0].Protocol != ProtoTCP || len(got[0].Ports) != 2 || got[0].Ports[1] != (PortRange{6000, 6010}) {
		t.Errorf("Grants: %+v", got)
	}
	if got := p.Grants("time.example.com"); len(got) != 2 || got[0].Protocol != ProtoUDP || got[1].Protocol != ProtoICMP {
		t.Errorf("Grants udp, icmp: %+v", got)
	}
	if p.TLSMode("time.example.com") != ModeDeny {
		t.Error("icmp rule allows tls")
	}
	if _, ok := p.Match(Request{Host: "time.example.com", Method: "GET", Path: "/"}); ok {
		t.Error("icmp rule matches http")
	}
	// 数値と範囲文字列で往復
	if b, _ := json.Marshal(p.Rules[5].Ports); string(b) != `[5432,"6000-6010"]` {
		t.Errorf("ports json: %s", b)
	}
	all := mustPolicy(t, `{"rules":[{"host":"*"}]}`)
	if all.TLSMode("anything.example") != ModeSplice {
		t.Error("allow all")
	}
}

func TestPolicyValidation(t *testing.T) {
	for _, s := range []string{
		`{"rules":[{"host":"a.com","unknown":1}]}`,
		`{"rules":[{"host":"a.com","credential":"missing"}]}`,
		`{"rules":[{"host":"a.com","ports":[5432],"path":"/x"}]}`,
		`{"rules":[{"host":"a.com","ports":[443]}]}`,
		`{"rules":[{"host":"1.1.1.0/33"}]}`,
		`{"rules":[{"host":"2001:db8::/32"}]}`,
		`{"rules":[{"host":"a.com/24"}]}`,
		`{"rules":[{"host":"a.com","ports":["1-100"]}]}`,
		`{"rules":[{"host":"a.com","protocol":"udp","ports":[443]}]}`,
		`{"rules":[{"host":"a.com","protocol":"udp"}]}`,
		`{"rules":[{"host":"a.com","protocol":"icmp","ports":[1]}]}`,
		`{"rules":[{"host":"a.com","protocol":"icmp","icmp_types":["ping"]}]}`,
		`{"rules":[{"host":"a.com","protocol":"tcp","ports":[22],"icmp_types":["echo-request"]}]}`,
		`{"rules":[{"host":"a.com","icmp_types":["echo-request"]}]}`,
		`{"rules":[{"host":"a.com","protocol":"ftp"}]}`,
		`{"rules":[{"host":"a.com","protocol":"https","ports":[8443]}]}`,
		`{"rules":[{"host":"a.com","protocol":"http","credential":"c"}],"credentials":{"c":{"header":"X","value":"v"}}}`,
		`{"rules":[{"host":"a.com","protocol":"tcp","ports":["10-5"]}]}`,
		`{"rules":[{"host":"a.com","protocol":"tcp","ports":[70000]}]}`,
		`{"rules":[{"host":"a.com","protocol":"tcp","ports":["x"]}]}`,
		`{"rules":[{"host":"a.com","protocol":"icmp","credential":"c"}],"credentials":{"c":{"header":"X","value":"v"}}}`,
		`{"rules":[{"host":"a..com"}]}`,
		`{"rules":[{"host":"a.com","path":"x"}]}`,
		`{"rules":[{"host":"a.com","graphql":{"operations":["read"]}}]}`,
		`{"rules":[],"credentials":{"c":{"header":"Host","value":"x"}}}`,
		`{"rules":[],"credentials":{"c":{"header":"X-Token","value":"a\nb"}}}`,
	} {
		if _, err := ParsePolicy([]byte(s)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestPathMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, path string
		ok            bool
	}{
		{"/repos/my-org/**", "/repos/my-org/x/pulls", true},
		{"/repos/my-org/**", "/repos/my-org", true},
		{"/repos/*/x", "/repos/a/x", true},
		{"/repos/*/x", "/repos/a/b/x", false},
		{"/a/**/z", "/a/b/c/z", true},
		{"/graphql", "/graphql/", false},
	} {
		if got := pathMatch(c.pattern, c.path); got != c.ok {
			t.Errorf("%s %s: %v", c.pattern, c.path, got)
		}
	}
	for _, c := range []struct {
		escaped, decoded string
		ok               bool
	}{
		{"/repos/my-org/x", "/repos/my-org/x", true},
		{"/repos/my-org/x/", "/repos/my-org/x/", true},
		{"/repos/my-org/../other", "/repos/my-org/../other", false},
		{"/repos/my-org%2F..%2Fother", "/repos/my-org/../other", false},
		{"/repos//x", "/repos//x", false},
	} {
		if got := CleanRequestPath(c.escaped, c.decoded); got != c.ok {
			t.Errorf("%s: %v", c.escaped, got)
		}
	}
}

func TestSelectOperation(t *testing.T) {
	doc := `fragment F on User { login } query A { viewer { ...F } } mutation B($s: String = "{") { x(a: $s) { y } }`
	if _, err := SelectOperation(doc, ""); err == nil {
		t.Error("multiple operations without name accepted")
	}
	if op, err := SelectOperation(doc, "B"); err != nil || op.Type != "mutation" {
		t.Errorf("B: %+v %v", op, err)
	}
	if op, err := SelectOperation(doc, "A"); err != nil || op.Type != "query" {
		t.Errorf("A: %+v %v", op, err)
	}
	if _, err := SelectOperation(doc, "C"); err == nil {
		t.Error("missing operation accepted")
	}
	if _, err := SelectOperation(`type Query { a: Int }`, ""); err == nil {
		t.Error("schema definition accepted")
	}
}

func TestResetScript(t *testing.T) {
	p := mustPolicy(t, `{"rules":[{"host":"1.1.1.1","protocol":"icmp"},{"host":"1.1.1.1/24","protocol":"udp","ports":[123,"120-125"]},{"host":"*","protocol":"tcp","ports":[22]},{"host":"a.com","ports":[2222]},{"host":"*.b.com","protocol":"icmp","icmp_types":["echo-request"]}]}`)
	if p.Rules[1].Host != "1.1.1.0/24" {
		t.Errorf("cidr not masked: %s", p.Rules[1].Host)
	}
	want := "flush set ip sandbox l4_allow\nflush set ip sandbox icmp_allow\nflush chain ip sandbox static\n" +
		"add rule ip sandbox static ip daddr 1.1.1.1/32 icmp type { 0-255 } goto allowed\n" +
		"add rule ip sandbox static ip daddr 1.1.1.0/24 meta l4proto udp th dport { 120-125 } goto allowed\n" +
		"add rule ip sandbox static ip daddr 0.0.0.0/0 meta l4proto tcp th dport { 22 } goto allowed\n"
	if got := resetScript(p); got != want {
		t.Errorf("reset script:\n%s\nwant:\n%s", got, want)
	}
	if got := resetScript(nil); got != "flush set ip sandbox l4_allow\nflush set ip sandbox icmp_allow\nflush chain ip sandbox static\n" {
		t.Errorf("reset script nil: %s", got)
	}
	// 静的な宛先はDNS連動の対象外
	if g := p.Grants("x.b.com"); len(g) != 1 || g[0].Protocol != ProtoICMP {
		t.Errorf("grants x.b.com: %+v", g)
	}
	if g := p.Grants("c.com"); len(g) != 0 || !p.AllowsName("c.com") {
		t.Errorf("grants c.com: %+v", g)
	}
}

func TestPolicyCIDRHost(t *testing.T) {
	p := mustPolicy(t, `{"rules":[{"host":"203.0.113.7/24","protocol":"https"},{"host":"198.51.100.1","protocol":"http"}]}`)
	for _, c := range []struct {
		req Request
		ok  bool
	}{
		{Request{Host: "203.0.113.200", Method: "GET", Path: "/", Secure: true}, true},
		{Request{Host: "203.0.114.1", Method: "GET", Path: "/", Secure: true}, false},
		{Request{Host: "198.51.100.1", Method: "GET", Path: "/"}, true},
		{Request{Host: "example.com", Method: "GET", Path: "/", Secure: true}, false},
	} {
		if _, ok := p.Match(c.req); ok != c.ok {
			t.Errorf("%+v: %v", c.req, ok)
		}
	}
	if p.TLSMode("203.0.113.9") != ModeSplice || p.AllowsName("example.com") {
		t.Error("cidr tls mode or name")
	}
}

func TestPolicyHTTPProtocols(t *testing.T) {
	p := mustPolicy(t, `{"rules":[{"host":"plain.example","protocol":"http"},{"host":"secure.example","protocol":"https","methods":["GET"]},{"host":"tls.example","protocol":"https"}]}`)
	for _, c := range []struct {
		name string
		req  Request
		ok   bool
	}{
		{"http rule over http", Request{Host: "plain.example", Method: "GET", Path: "/"}, true},
		{"http rule over https", Request{Host: "plain.example", Method: "GET", Path: "/", Secure: true}, false},
		{"https rule over https", Request{Host: "secure.example", Method: "GET", Path: "/", Secure: true}, true},
		{"https rule over http", Request{Host: "secure.example", Method: "GET", Path: "/"}, false},
	} {
		if _, ok := p.Match(c.req); ok != c.ok {
			t.Errorf("%s: %v", c.name, ok)
		}
	}
	for host, want := range map[string]Mode{"plain.example": ModeDeny, "secure.example": ModeInspect, "tls.example": ModeSplice} {
		if got := p.TLSMode(host); got != want {
			t.Errorf("%s: mode %v, want %v", host, got, want)
		}
	}
	if !p.AllowsName("plain.example") || len(p.Grants("tls.example")) != 0 {
		t.Error("http rules are not network grants")
	}
}

func TestPolicyErrorMessage(t *testing.T) {
	_, err := ParsePolicy([]byte(`{"rules":[{"host":"a.com"},{"host":"a..com"}]}`))
	if err == nil || err.Error() != `invalid egress policy: rules[1]: invalid host "a..com"` {
		t.Errorf("error: %v", err)
	}
}

func TestICMPTypeElements(t *testing.T) {
	p := mustPolicy(t, `{"rules":[{"host":"a.com","protocol":"icmp","icmp_types":["timestamp-reply","echo-request","timestamp-request"]}]}`)
	_, icmp := grantElements(netip.MustParseAddr("192.0.2.1"), p.Grants("a.com"), "")
	if want := []string{"192.0.2.1 . 8", "192.0.2.1 . 13-14"}; !slices.Equal(icmp, want) {
		t.Errorf("icmp elements %v, want %v", icmp, want)
	}
}

func TestGraphQLAmbiguousRequest(t *testing.T) {
	p := mustPolicy(t, examplePolicy)
	for _, body := range []string{
		`{"query":"mutation Evil { a }","Query":"query Safe { a }"}`,
		`{"query":"mutation Evil { a }","query":"query Safe { a }"}`,
		`[{"query":"mutation Evil { a }","query":"query Safe { a }"}]`,
	} {
		req := Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(body)}
		if r, ok := p.Match(req); ok && r.Credential != "" {
			t.Errorf("%s: matched credential rule", body)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/graphql?query=query+Safe+%7B+a+%7D&query=mutation+Evil+%7B+a+%7D", nil)
	if _, err := GraphQLOperations(r); err == nil {
		t.Error("duplicate query parameter accepted")
	}
}

func TestGraphQLLargeBodyRestored(t *testing.T) {
	orig := make([]byte, maxGraphQLBody+100)
	for i := range orig {
		orig[i] = byte('a' + i%26)
	}
	r := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(orig))
	if _, err := GraphQLOperations(r); err == nil {
		t.Fatal("large body accepted")
	}
	got, err := io.ReadAll(r.Body)
	if err != nil || !bytes.Equal(got, orig) {
		t.Errorf("body not restored: len %d, err %v", len(got), err)
	}
}
