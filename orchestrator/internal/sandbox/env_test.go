package sandbox

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateEnv(t *testing.T) {
	s := func(v string) *string { return &v }
	ok := map[string]*string{"API_TOKEN": s("x"), "_A1": s("a\tb\nc"), "EMPTY": s("")}
	if err := ValidateEnv(ok, false); err != nil {
		t.Errorf("valid: %v", err)
	}
	if err := ValidateEnv(map[string]*string{"A": nil}, true); err != nil {
		t.Errorf("null in patch: %v", err)
	}
	for name, vars := range map[string]map[string]*string{
		"null in replace": {"A": nil},
		"leading digit":   {"1A": s("x")},
		"hyphen":          {"A-B": s("x")},
		"reserved":        {"PATH": s("/bin")},
		"nul":             {"A": s("a\x00b")},
		"escape":          {"A": s("a\x1bb")},
		"invalid utf8":    {"A": s("\xff")},
		"too long":        {"A": s(strings.Repeat("x", maxEnvValue+1))},
	} {
		if err := ValidateEnv(vars, false); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := map[string]*string{}
	for i := range 9 {
		many["K"+strings.Repeat("x", i)] = s(strings.Repeat("v", maxEnvValue))
	}
	if err := ValidateEnv(many, false); !errors.Is(err, ErrInvalid) {
		t.Errorf("total size: %v", err)
	}
}
