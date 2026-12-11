package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readVersion(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestEnsureWritesCurrentVersion(t *testing.T) {
	dir := t.TempDir()
	if err := Ensure(dir, nil); err != nil {
		t.Fatal(err)
	}
	if v := readVersion(t, dir); v != "1" {
		t.Errorf("version %s", v)
	}
}

func TestEnsureMigratesInOrder(t *testing.T) {
	dir := t.TempDir()
	var ran []int
	step := func(n int) Migration {
		return func(string) error { ran = append(ran, n); return nil }
	}
	if err := Ensure(dir, []Migration{step(1), step(2)}); err != nil {
		t.Fatal(err)
	}
	if v := readVersion(t, dir); v != "3" || len(ran) != 2 || ran[0] != 1 || ran[1] != 2 {
		t.Errorf("version %s ran %v", v, ran)
	}
	ran = nil
	if err := Ensure(dir, []Migration{step(1), step(2)}); err != nil || len(ran) != 0 {
		t.Errorf("rerun: %v ran %v", err, ran)
	}
}

func TestEnsureRejectsNewerVersion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, nil); err == nil || !strings.Contains(err.Error(), "newer release") {
		t.Errorf("err %v", err)
	}
	if v := readVersion(t, dir); v != "2" {
		t.Errorf("version rewritten to %s", v)
	}
}
