// GitHubのリリースからの実行ファイル置換
package selfupdate

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	Repository = "chan-mai/sandbox"
	// releaseワークフローの署名主体
	signerIdentity = "https://github.com/" + Repository + "/.github/workflows/release.yaml@refs/heads/develop"
	signerIssuer   = "https://token.actions.githubusercontent.com"
	maxDownload    = 512 << 20
	binaryName     = "orchestrator"
)

var (
	ErrBusy    = errors.New("update already in progress")
	ErrInvalid = errors.New("invalid update request")
	versionRe  = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
)

// いずれかのattestation有効時nil
type Verifier func(ctx context.Context, digest []byte, bundles []json.RawMessage) error

type Updater struct {
	// シンボリックリンク解決済み
	Exe        string
	ReleaseURL string
	APIURL     string
	Client     *http.Client
	Verify     Verifier

	mu sync.Mutex
}

func New(exe string, verify Verifier) *Updater {
	return &Updater{
		Exe:        exe,
		ReleaseURL: "https://github.com/" + Repository + "/releases/download",
		APIURL:     "https://api.github.com",
		Client:     &http.Client{Timeout: 5 * time.Minute},
		Verify:     verify,
	}
}

func Supported(exe string) bool {
	if strings.HasPrefix(exe, "/nix/store/") {
		return false
	}
	f, err := os.CreateTemp(filepath.Dir(exe), ".orchestrator-probe-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

func (u *Updater) Update(ctx context.Context, version string) error {
	if !versionRe.MatchString(version) {
		return fmt.Errorf("version %q is not x.y.z: %w", version, ErrInvalid)
	}
	if !u.mu.TryLock() {
		return ErrBusy
	}
	defer u.mu.Unlock()
	archive := fmt.Sprintf("%s-%s-linux-%s.tar.gz", binaryName, version, runtime.GOARCH)
	base := fmt.Sprintf("%s/v%s/", u.ReleaseURL, version)
	sums, err := u.get(ctx, base+"SHA256SUMS", 1<<20)
	if err != nil {
		return err
	}
	want, err := lookupSum(sums, archive)
	if err != nil {
		return err
	}
	data, err := u.get(ctx, base+archive, maxDownload)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(data)
	if !bytes.Equal(digest[:], want) {
		return fmt.Errorf("%s: sha256 %x does not match SHA256SUMS", archive, digest)
	}
	bundles, err := u.attestations(ctx, digest[:])
	if err != nil {
		return err
	}
	if err := u.Verify(ctx, digest[:], bundles); err != nil {
		return fmt.Errorf("%s: attestation: %w", archive, err)
	}
	tmp, err := u.extract(data)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	out, err := exec.CommandContext(ctx, tmp, "-version").Output()
	if err != nil {
		return fmt.Errorf("run new binary: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != version {
		return fmt.Errorf("new binary reports version %q, want %q", got, version)
	}
	prev := u.Exe + ".prev"
	if err := os.Remove(prev); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Link(u.Exe, prev); err != nil {
		return err
	}
	return os.Rename(tmp, u.Exe)
}

func (u *Updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := u.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("GET %s: response exceeds %d bytes", url, limit)
	}
	return b, nil
}

func lookupSum(sums []byte, name string) ([]byte, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			return hex.DecodeString(f[0])
		}
	}
	return nil, fmt.Errorf("SHA256SUMS has no entry for %s", name)
}

func (u *Updater) attestations(ctx context.Context, digest []byte) ([]json.RawMessage, error) {
	url := fmt.Sprintf("%s/repos/%s/attestations/sha256:%x", u.APIURL, Repository, digest)
	b, err := u.get(ctx, url, 16<<20)
	if err != nil {
		return nil, err
	}
	var res struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return nil, fmt.Errorf("decode attestations: %w", err)
	}
	out := make([]json.RawMessage, 0, len(res.Attestations))
	for _, a := range res.Attestations {
		out = append(out, a.Bundle)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no attestation for sha256:%x", digest)
	}
	return out, nil
}

// 同一ファイルシステムでのrename用
func (u *Updater) extract(data []byte) (string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("archive has no %s", binaryName)
		}
		if err != nil {
			return "", err
		}
		if h.Typeflag != tar.TypeReg || filepath.Clean(h.Name) != binaryName {
			continue
		}
		f, err := os.CreateTemp(filepath.Dir(u.Exe), ".orchestrator-update-*")
		if err != nil {
			return "", err
		}
		_, err = io.Copy(f, tr)
		if err == nil {
			err = f.Chmod(0o755)
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(f.Name())
			return "", err
		}
		return f.Name(), nil
	}
}
