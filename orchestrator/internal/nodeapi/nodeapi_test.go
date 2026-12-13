package nodeapi

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chan-mai/sandbox/orchestrator/internal/selfupdate"
)

func TestRelayEndsWhenGuestCloses(t *testing.T) {
	guest := make(chan net.Conn, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up, vm := net.Pipe()
		guest <- vm
		defer up.Close()
		relay(w, r, up)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP2(true)
	cc, err := tr.NewClientConn(ctx, "https", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	// 送信側は開いたまま
	pr, pw := io.Pipe()
	defer pw.Close()
	req, _ := http.NewRequestWithContext(ctx, http.MethodConnect, "https://vm-1:22", pr)
	req.Host = "vm-1:22"
	res, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}

	vm := <-guest
	go func() {
		buf := make([]byte, 5)
		io.ReadFull(vm, buf)
		vm.Write(buf)
		vm.Close()
	}()
	if _, err := pw.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read after guest close: %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("relayed %q", got)
	}
}

func TestUpdateRejected(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	post := func(s *Server, body string) int {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/v1/update", strings.NewReader(body)))
		return w.Code
	}
	disabled := New(nil, nil, log, "1.0.0")
	if code := post(disabled, `{"version":"1.0.1"}`); code != http.StatusConflict {
		t.Errorf("disabled: %d", code)
	}
	restarted := false
	enabled := New(nil, nil, log, "1.0.0")
	enabled.EnableUpdate(selfupdate.New(filepath.Join(t.TempDir(), "orchestrator"), nil), func() { restarted = true })
	if code := post(enabled, `{"version":"v1.0.1"}`); code != http.StatusBadRequest {
		t.Errorf("invalid version: %d", code)
	}
	time.Sleep(1500 * time.Millisecond)
	if restarted {
		t.Error("restarted after failed update")
	}
}
