package api

import "testing"

func TestPreviewTarget(t *testing.T) {
	s := &Server{previewDomain: "localhost"}
	cases := map[string]struct {
		id   string
		port int
		ok   bool
	}{
		"p3000-vm-0123abcd.localhost:7070":   {"vm-0123abcd", 3000, true},
		"P8080-VM-0123ABCD.LOCALHOST":        {"vm-0123abcd", 8080, true},
		"p70000-vm-0123abcd.localhost":       {"", 0, false},
		"p3000-vm-0123abcd.example.com":      {"", 0, false},
		"x.p3000-vm-0123abcd.localhost":      {"", 0, false},
		"localhost:7070":                     {"", 0, false},
		"p3000-vm-0123abcd.localhost.evil.x": {"", 0, false},
	}
	for host, want := range cases {
		id, port, ok := s.previewTarget(host)
		if ok != want.ok || (ok && (id != want.id || port != want.port)) {
			t.Errorf("%s: got %q %d %v", host, id, port, ok)
		}
	}
	if _, _, ok := (&Server{}).previewTarget("p3000-vm-0123abcd.localhost"); ok {
		t.Error("preview enabled without domain")
	}
}
