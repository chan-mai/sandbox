package egress

import (
	"errors"
	"net/http"
	"net/http/httptest"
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
    { "host": "db.example.com", "ports": [5432] }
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
	if got := p.TCPPorts("db.example.com"); len(got) != 1 || got[0] != 5432 {
		t.Errorf("TCPPorts: %v", got)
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
		`{"rules":[{"host":"*","ports":[5432]}]}`,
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

func TestPolicyErrorMessage(t *testing.T) {
	_, err := ParsePolicy([]byte(`{"rules":[{"host":"a.com"},{"host":"a..com"}]}`))
	if err == nil || err.Error() != `invalid egress policy: rules[1]: invalid host "a..com"` {
		t.Errorf("error: %v", err)
	}
}
