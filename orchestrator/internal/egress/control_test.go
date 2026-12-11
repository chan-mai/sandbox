package egress

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
)

func TestUnregisterRetriedAfterFailure(t *testing.T) {
	dir := t.TempDir()
	c, err := NewController("", dir, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	c.started = true
	ln, err := net.Listen("unix", filepath.Join(dir, controlSocket))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	fail := true
	var deleted []string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.Method == http.MethodDelete {
			deleted = append(deleted, r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	c.UnregisterVM("vm-00000001")
	c.UnregisterVM("vm-00000002")
	c.retryUnregister()
	if len(c.unregister) != 2 {
		t.Fatalf("pending after failed retry: %v", c.unregister)
	}

	// 同じIDの再登録時は再送対象外
	c.RegisterVM("vm-00000002", VMNetwork{})
	mu.Lock()
	fail = false
	mu.Unlock()
	c.retryUnregister()
	if len(c.unregister) != 0 {
		t.Errorf("pending after retry: %v", c.unregister)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(deleted) != 1 || deleted[0] != "/v1/vms/vm-00000001" {
		t.Errorf("deleted: %v", deleted)
	}
}
