package firecracker

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func serveFake(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "api.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return New(sock)
}

func TestInfoAndPause(t *testing.T) {
	var gotBody map[string]string
	c := serveFake(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			w.Write([]byte(`{"id":"x","state":"Running","vmm_version":"1.18.0","app_name":"Firecracker"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/vm":
			json.NewDecoder(r.Body).Decode(&gotBody)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
	info, err := c.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.State != StateRunning {
		t.Errorf("state = %q", info.State)
	}
	if err := c.Pause(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotBody["state"] != "Paused" {
		t.Errorf("pause body = %v", gotBody)
	}
}

func TestFaultMessage(t *testing.T) {
	c := serveFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"fault_message":"Loading a microVM snapshot not allowed after configuring boot-specific resources."}`))
	})
	err := c.LoadSnapshot(context.Background(), SnapshotLoadParams{SnapshotPath: "s"})
	if err == nil || !strings.Contains(err.Error(), "not allowed after configuring") {
		t.Fatalf("err = %v", err)
	}
}
