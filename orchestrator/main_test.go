package main

import (
	"slices"
	"testing"
)

func TestSubcommand(t *testing.T) {
	cases := []struct {
		args []string
		rest []string
		ok   bool
	}{
		{[]string{"enroll", "alice"}, []string{"alice"}, true},
		{[]string{"-image=/nix/store/x", "enroll", "-admin-socket", "/s", "alice"}, []string{"-admin-socket", "/s", "alice"}, true},
		{[]string{"-image=/nix/store/x", "-shapes", "2x2048"}, nil, false},
		{[]string{"-image=/nix/store/x"}, nil, false},
		{nil, nil, false},
	}
	for _, c := range cases {
		rest, ok := subcommand(c.args, "enroll")
		if ok != c.ok || (ok && !slices.Equal(rest, c.rest)) {
			t.Errorf("subcommand(%q) = %q %v", c.args, rest, ok)
		}
	}
}
