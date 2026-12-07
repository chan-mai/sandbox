package egress

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAuditLogIgnoresWritesAfterClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "egress.log")
	a := newAuditLog(path)
	a.write(LogEntry{Protocol: "dns", Host: "example.com", Decision: "allow"})
	a.close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	a.write(LogEntry{Protocol: "dns", Host: "example.com", Decision: "allow"})
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("log recreated after close: %v", err)
	}
}
