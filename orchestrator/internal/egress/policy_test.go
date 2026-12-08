package egress

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
	if got := p.NameSets("db.example.com"); !slices.Equal(got, []string{"p0_r5"}) {
		t.Errorf("NameSets: %v", got)
	}
	if got := p.NameSets("time.example.com"); !slices.Equal(got, []string{"p0_r6", "p0_r7"}) {
		t.Errorf("NameSets udp, icmp: %v", got)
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
		`{"rules":[{"host":"a.com","action":"block"}]}`,
		`{"rules":[{"host":"a.com","action":"deny","credential":"c"}],"credentials":{"c":{"header":"X","value":"v"}}}`,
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
	p := mustPolicy(t, `{"rules":[{"host":"1.1.1.1","protocol":"icmp"},{"host":"1.1.1.1/24","protocol":"udp","ports":[123,"120-125"]},{"host":"a.com","ports":[22],"action":"deny"},{"host":"*","protocol":"tcp","ports":[22]},{"host":"a.com","ports":[2222]},{"host":"*.b.com","protocol":"icmp","icmp_types":["echo-request"]},{"host":"c.com","action":"deny"},{"host":"10.0.0.0/8","action":"deny"},{"host":"d.com","methods":["DELETE"],"action":"deny"}]}`)
	if p.Rules[1].Host != "1.1.1.0/24" {
		t.Errorf("cidr not masked: %s", p.Rules[1].Host)
	}
	p.gen = 2
	want := "flush chain ip sandbox policy_rules\n" +
		"add rule ip sandbox policy_rules ip daddr 1.1.1.1/32 meta l4proto icmp goto allowed\n" +
		"add rule ip sandbox policy_rules ip daddr 1.1.1.0/24 meta l4proto udp th dport { 120-125 } goto allowed\n" +
		"add set ip sandbox p2_r2 { type ipv4_addr; flags timeout; }\nflush set ip sandbox p2_r2\n" +
		"add rule ip sandbox policy_rules ip daddr @p2_r2 meta l4proto tcp th dport { 22 } goto rule_denied\n" +
		"add rule ip sandbox policy_rules ip daddr 0.0.0.0/0 meta l4proto tcp th dport { 22 } goto allowed\n" +
		"add set ip sandbox p2_r4 { type ipv4_addr; flags timeout; }\nflush set ip sandbox p2_r4\n" +
		"add rule ip sandbox policy_rules ip daddr @p2_r4 meta l4proto tcp th dport { 2222 } goto allowed\n" +
		"add set ip sandbox p2_r5 { type ipv4_addr; flags timeout; }\nflush set ip sandbox p2_r5\n" +
		"add rule ip sandbox policy_rules ip daddr @p2_r5 icmp type { 8 } goto allowed\n" +
		"add set ip sandbox p2_r6 { type ipv4_addr; flags timeout; }\nflush set ip sandbox p2_r6\n" +
		"add rule ip sandbox policy_rules ip daddr @p2_r6 goto rule_denied\n" +
		"add rule ip sandbox policy_rules ip daddr 10.0.0.0/8 goto rule_denied\n"
	if got := resetScript(nil, p); got != want {
		t.Errorf("reset script:\n%s\nwant:\n%s", got, want)
	}
	want = "flush chain ip sandbox policy_rules\ndestroy set ip sandbox p2_r2\ndestroy set ip sandbox p2_r4\ndestroy set ip sandbox p2_r5\ndestroy set ip sandbox p2_r6\n"
	if got := resetScript(p, nil); got != want {
		t.Errorf("reset script nil:\n%s\nwant:\n%s", got, want)
	}
	// 静的な宛先はDNS連動の対象外
	if g := p.NameSets("x.a.com"); len(g) != 0 {
		t.Errorf("sets x.a.com: %v", g)
	}
	if g := p.NameSets("a.com"); !slices.Equal(g, []string{"p2_r2", "p2_r4"}) {
		t.Errorf("sets a.com: %v", g)
	}
	if g := p.NameSets("e.com"); len(g) != 0 || !p.AllowsName("e.com") {
		t.Errorf("sets e.com: %v", g)
	}
}

func TestPolicyDeny(t *testing.T) {
	p := mustPolicy(t, `{"rules":[
		{"host":"api.github.com","methods":["DELETE"],"action":"deny"},
		{"host":"api.github.com","path":"/graphql","graphql":{"operations":["mutation"]},"action":"deny"},
		{"host":"blocked.github.com","action":"deny"},
		{"host":"ssh.github.com","protocol":"tcp","ports":[22],"action":"deny"},
		{"host":"plain.github.com","protocol":"http","action":"deny"},
		{"host":"*.github.com"},
		{"host":"api.github.com","action":"deny"},
		{"host":"evil.example","action":"deny"},
		{"host":"*"}
	]}`)
	for _, c := range []struct {
		name string
		req  Request
		deny bool
	}{
		{"conditional deny", Request{Host: "api.github.com", Method: "DELETE", Path: "/x", Secure: true}, true},
		{"conditional deny other method", Request{Host: "api.github.com", Method: "GET", Path: "/x", Secure: true}, false},
		{"graphql mutation", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`{"query":"mutation { a }"}`)}, true},
		{"graphql batch with mutation", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`[{"query":"{ a }"},{"query":"mutation { b }"}]`)}, true},
		{"graphql invalid", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`{"query":"mutation {"}`)}, true},
		{"graphql query", Request{Host: "api.github.com", Method: "POST", Path: "/graphql", Secure: true, GraphQL: gqlBody(`{"query":"{ a }"}`)}, false},
		{"deny all", Request{Host: "blocked.github.com", Method: "GET", Path: "/", Secure: true}, true},
		{"tcp deny is not http", Request{Host: "ssh.github.com", Method: "GET", Path: "/", Secure: true}, false},
		{"http deny over http", Request{Host: "plain.github.com", Method: "GET", Path: "/"}, true},
		{"http deny over https", Request{Host: "plain.github.com", Method: "GET", Path: "/", Secure: true}, false},
		{"later deny", Request{Host: "evil.example", Method: "GET", Path: "/"}, true},
	} {
		r, ok := p.Match(c.req)
		if !ok || r.denies() != c.deny {
			t.Errorf("%s: ok=%v rule=%+v", c.name, ok, r)
		}
	}
	for host, want := range map[string]Mode{
		"api.github.com":     ModeInspect,
		"blocked.github.com": ModeDeny,
		"plain.github.com":   ModeSplice,
		"ssh.github.com":     ModeSplice,
		"evil.example":       ModeDeny,
		"other.example":      ModeSplice,
	} {
		if got := p.TLSMode(host); got != want {
			t.Errorf("%s: mode %v, want %v", host, got, want)
		}
	}
	for name, want := range map[string]bool{
		"api.github.com":     true,
		"blocked.github.com": false,
		"ssh.github.com":     true,
		"plain.github.com":   true,
		"evil.example":       false,
		"other.example":      true,
	} {
		if got := p.AllowsName(name); got != want {
			t.Errorf("AllowsName(%s) = %v", name, got)
		}
	}
	// 先行する許可で後続の全拒否は無効
	if p.TLSMode("api.github.com") == ModeDeny {
		t.Error("later deny all applied")
	}
	if g := p.NameSets("api.github.com"); !slices.Equal(g, []string{"p0_r6"}) {
		t.Errorf("sets api.github.com: %v", g)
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
	if !p.AllowsName("plain.example") || len(p.NameSets("tls.example")) != 0 {
		t.Error("http rules are not network grants")
	}
}

func TestPolicyErrorMessage(t *testing.T) {
	_, err := ParsePolicy([]byte(`{"rules":[{"host":"a.com"},{"host":"a..com"}]}`))
	if err == nil || err.Error() != `invalid egress policy: rules[1]: invalid host "a..com"` {
		t.Errorf("error: %v", err)
	}
}

func TestICMPTypeMatch(t *testing.T) {
	p := mustPolicy(t, `{"rules":[{"host":"a.com","protocol":"icmp","icmp_types":["timestamp-reply","echo-request","timestamp-request"]}]}`)
	if got, want := p.Rules[0].nftMatch(), " icmp type { 8, 13-14 }"; got != want {
		t.Errorf("icmp match %q, want %q", got, want)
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
