package sandbox

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	baseFile         = "base.json"
	baseBuildTimeout = 5 * time.Minute
	// CDP, Selkies応答後のデスクトップ初期化待ち
	baseSettle = 5 * time.Second
)

type baseInfo struct {
	Key       string    `json:"key"`
	CreatedAt time.Time `json:"created_at"`
}

func (m *Manager) basesDir() string { return filepath.Join(m.root, "bases") }

// image.json, huge_pages, shape, egressのルートCA変更時に別キー
func (m *Manager) baseKey(shape Shape) (string, error) {
	data, err := json.Marshal(struct {
		Image     *Image
		HugePages string
		Shape     Shape
		EgressCA  string `json:",omitempty"`
	}{m.img, m.opts.HugePages, shape, m.egressRoot()})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8]), nil
}

func (m *Manager) initBase() error {
	if err := os.MkdirAll(m.basesDir(), 0o755); err != nil {
		return err
	}
	if err := setNoCOW(m.basesDir()); err != nil {
		return err
	}
	keys := map[string]Shape{}
	for _, s := range m.allowedShapes() {
		key, err := m.baseKey(s)
		if err != nil {
			return err
		}
		keys[key] = s
	}
	entries, err := os.ReadDir(m.basesDir())
	if err != nil {
		return err
	}
	for _, ent := range entries {
		dir := filepath.Join(m.basesDir(), ent.Name())
		if s, ok := keys[ent.Name()]; ok {
			if _, err := os.Stat(filepath.Join(dir, baseFile)); err == nil {
				m.bases[s.String()] = dir
				continue
			}
		}
		m.log.Info("removing stale base snapshot", "dir", dir)
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) egressRoot() string {
	if m.opts.Egress == nil {
		return ""
	}
	return m.opts.Egress.RootFingerprint()
}

// egress有効時はgatewayからのCA受信後に作成
func (m *Manager) ensureBase(shape Shape) {
	if !m.opts.Base || m.opts.Egress != nil && m.egressRoot() == "" {
		return
	}
	name := shape.String()
	m.baseMu.Lock()
	if m.bases[name] != "" || m.baseBuilding[name] {
		m.baseMu.Unlock()
		return
	}
	m.baseBuilding[name] = true
	m.baseMu.Unlock()
	go func() {
		start := time.Now()
		dir, err := m.buildBase(context.Background(), shape)
		stale := false
		if err == nil {
			key, kerr := m.baseKey(shape)
			stale = kerr != nil || filepath.Base(dir) != key
		}
		m.baseMu.Lock()
		delete(m.baseBuilding, name)
		if err == nil && !stale {
			m.bases[name] = dir
		}
		m.baseMu.Unlock()
		if err != nil {
			m.log.Error("build base snapshot", "shape", name, "err", err)
			return
		}
		// 作成中のルートCA変更
		if stale {
			os.RemoveAll(dir)
			m.ensureBase(shape)
			return
		}
		m.log.Info("base snapshot ready", "shape", name, "dir", dir, "elapsed", time.Since(start))
	}()
}

func (m *Manager) buildBase(ctx context.Context, shape Shape) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, baseBuildTimeout)
	defer cancel()
	key, err := m.baseKey(shape)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(m.basesDir(), key)
	tmp := dir + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return "", err
	}

	e, err := m.coldCreate(ctx, newVM{baseBuilder: true, image: m.current.info, shape: shape})
	if err != nil {
		return "", err
	}
	defer m.discard(e)
	m.log.Info("building base snapshot", "builder", e.vm.ID)
	if err := m.waitServices(ctx, e); err != nil {
		return "", err
	}
	if m.opts.Egress != nil {
		if err := m.installGuestCA(ctx, e); err != nil {
			return "", fmt.Errorf("install egress ca: %w", err)
		}
		// CA導入時のChromium再起動待ち
		if err := m.waitServices(ctx, e); err != nil {
			return "", err
		}
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(baseSettle):
	}

	e.mu.Lock()
	err = m.snapshotTo(ctx, e, tmp)
	e.mu.Unlock()
	if err == nil {
		err = writeJSON(filepath.Join(tmp, baseFile), baseInfo{Key: key, CreatedAt: time.Now().UTC()})
	}
	if err == nil {
		err = os.Rename(tmp, dir)
	}
	if err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return dir, nil
}

func (m *Manager) waitServices(ctx context.Context, e *vmEntry) error {
	uds := filepath.Join(e.dir, vsockSocket)
	for {
		pctx, cancel := context.WithTimeout(ctx, time.Second)
		ok := probeHTTP(pctx, uds, CDPPort, "/json/version") && probeHTTP(pctx, uds, DesktopPort, "/")
		cancel()
		if ok {
			return nil
		}
		if !processAlive(e.vm.PID, e.dir) {
			return fmt.Errorf("base builder %s exited, see %s", e.vm.ID, filepath.Join(e.dir, consoleLog))
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for base builder services: %w", ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// 復帰直後の時計はスナップショット作成時刻
func (m *Manager) syncGuestClock(ctx context.Context, e *vmEntry) {
	uds := filepath.Join(e.dir, vsockSocket)
	var err error
	for range 10 {
		if err = setGuestClock(ctx, uds); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	m.log.Warn("set guest clock", "vm", e.vm.ID, "err", err)
}

func setGuestClock(ctx context.Context, uds string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := DialVsock(ctx, uds, ClockPort)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	if _, err := fmt.Fprintf(conn, "%d\n", time.Now().UnixNano()); err != nil {
		return err
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return err
	}
	if strings.TrimSpace(line) != "ok" {
		return errors.New("guest rejected clock: " + strings.TrimSpace(line))
	}
	return nil
}
