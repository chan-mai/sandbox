package logfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotateKeepsAppendWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.log")
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o640)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.WriteString("0123456789")

	if err := Rotate(path, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatal("rotated at limit")
	}

	w.WriteString("abc")
	if err := Rotate(path, 10); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(path + ".1")
	if err != nil || string(old) != "0123456789abc" {
		t.Fatalf("old generation = %q %v", old, err)
	}
	if st, err := os.Stat(path + ".1"); err != nil || st.Mode().Perm() != 0o640 {
		t.Errorf("old generation mode = %v %v", st.Mode().Perm(), err)
	}
	w.WriteString("next")
	cur, err := os.ReadFile(path)
	if err != nil || string(cur) != "next" {
		t.Errorf("current after rotate = %q %v", cur, err)
	}

	w.WriteString(strings.Repeat("x", 10))
	if err := Rotate(path, 10); err != nil {
		t.Fatal(err)
	}
	if old, _ := os.ReadFile(path + ".1"); string(old) != "next"+strings.Repeat("x", 10) {
		t.Errorf("second rotation replaced old generation with %q", old)
	}
	if _, err := os.Stat(path + ".1.tmp"); err == nil {
		t.Error("temporary file left")
	}
}

func TestRotateMissingFile(t *testing.T) {
	if err := Rotate(filepath.Join(t.TempDir(), "none.log"), 1); err != nil {
		t.Fatal(err)
	}
}
