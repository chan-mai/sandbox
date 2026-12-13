package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func archiveOf(t *testing.T, script string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct{ name, body string }{{"LICENSE", "license"}, {binaryName, script}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(f.body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

type release struct {
	version string
	archive []byte
	sum     []byte
}

func newUpdater(t *testing.T, r release, verify Verifier) *Updater {
	t.Helper()
	name := fmt.Sprintf("%s-%s-linux-%s.tar.gz", binaryName, r.version, runtime.GOARCH)
	sum := r.sum
	if sum == nil {
		s := sha256.Sum256(r.archive)
		sum = s[:]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v"+r.version+"/SHA256SUMS", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "%x  web-%s.tar.gz\n%x  %s\n", sha256.Sum256(nil), r.version, sum, name)
	})
	mux.HandleFunc("GET /v"+r.version+"/"+name, func(w http.ResponseWriter, _ *http.Request) {
		w.Write(r.archive)
	})
	mux.HandleFunc("GET /repos/"+Repository+"/attestations/{digest}", func(w http.ResponseWriter, req *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"attestations": []any{map[string]any{"bundle": map[string]string{"digest": req.PathValue("digest")}}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	exe := filepath.Join(t.TempDir(), binaryName)
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	u := New(exe, verify)
	u.ReleaseURL, u.APIURL = srv.URL, srv.URL
	return u
}

func acceptAll(_ context.Context, digest []byte, bundles []json.RawMessage) error {
	want := fmt.Sprintf(`{"digest":"sha256:%x"}`, digest)
	if len(bundles) != 1 || strings.TrimSpace(string(bundles[0])) != want {
		return fmt.Errorf("bundles %s", bundles)
	}
	return nil
}

func content(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertUnchanged(t *testing.T, u *Updater) {
	t.Helper()
	if got := content(t, u.Exe); got != "old" {
		t.Errorf("executable replaced: %q", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(u.Exe))
	if len(entries) != 1 {
		t.Errorf("leftover files: %v", entries)
	}
}

func TestUpdateReplacesExecutable(t *testing.T) {
	script := "#!/bin/sh\necho 1.2.3\n"
	u := newUpdater(t, release{version: "1.2.3", archive: archiveOf(t, script)}, acceptAll)
	if err := u.Update(context.Background(), "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if got := content(t, u.Exe); got != script {
		t.Errorf("executable %q", got)
	}
	if got := content(t, u.Exe+".prev"); got != "old" {
		t.Errorf("prev %q", got)
	}
}

func TestUpdateRejects(t *testing.T) {
	good := "#!/bin/sh\necho 1.2.3\n"
	cases := []struct {
		name   string
		r      release
		verify Verifier
		want   string
	}{
		{"checksum", release{version: "1.2.3", archive: archiveOf(t, good), sum: make([]byte, 32)}, acceptAll, "does not match SHA256SUMS"},
		{"attestation", release{version: "1.2.3", archive: archiveOf(t, good)}, func(context.Context, []byte, []json.RawMessage) error {
			return errors.New("untrusted")
		}, "untrusted"},
		{"version", release{version: "1.2.3", archive: archiveOf(t, "#!/bin/sh\necho 1.2.2\n")}, acceptAll, `reports version "1.2.2"`},
		{"failing binary", release{version: "1.2.3", archive: archiveOf(t, "#!/bin/sh\nexit 1\n")}, acceptAll, "run new binary"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := newUpdater(t, c.r, c.verify)
			err := u.Update(context.Background(), "1.2.3")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
			assertUnchanged(t, u)
		})
	}
}

func TestUpdateRequestValidation(t *testing.T) {
	u := newUpdater(t, release{version: "1.2.3", archive: archiveOf(t, "")}, acceptAll)
	for _, v := range []string{"", "v1.2.3", "1.2", "1.2.3/../x"} {
		if err := u.Update(context.Background(), v); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", v, err)
		}
	}
	if err := u.Update(context.Background(), "9.9.9"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("missing release: %v", err)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.Update(context.Background(), "1.2.3"); !errors.Is(err, ErrBusy) {
		t.Errorf("concurrent update: %v", err)
	}
}

func TestSigstoreVerifierRelease(t *testing.T) {
	version := os.Getenv("SANDBOX_RELEASE_TEST")
	if version == "" {
		t.Skip("SANDBOX_RELEASE_TEST is not set")
	}
	u := New(filepath.Join(t.TempDir(), binaryName), SigstoreVerifier(t.TempDir()))
	ctx := context.Background()
	name := fmt.Sprintf("%s-%s-linux-%s.tar.gz", binaryName, version, runtime.GOARCH)
	data, err := u.get(ctx, fmt.Sprintf("%s/v%s/%s", u.ReleaseURL, version, name), maxDownload)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	bundles, err := u.attestations(ctx, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Verify(ctx, digest[:], bundles); err != nil {
		t.Fatal(err)
	}
	other := sha256.Sum256([]byte("tampered"))
	if err := u.Verify(ctx, other[:], bundles); err == nil {
		t.Error("attestation accepted for another digest")
	}
}
