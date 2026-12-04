package sandbox

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeImage(t *testing.T, img string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "image.json")
	if err := os.WriteFile(p, []byte(img), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadImageAndVMConfigDropsNetwork(t *testing.T) {
	p := writeImage(t, `{
		"firecracker": "/nix/store/x/bin/firecracker",
		"args": ["--enable-pci"],
		"config": {"machine-config": {"vcpu_count": 2}, "network-interfaces": [{"iface_id": "eth0"}]},
		"volumes": [{"image": "home.img", "size": 16, "fsType": "ext4", "label": null, "mkfsExtraArgs": []}]
	}`)
	img, err := LoadImage(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(img.Volumes) != 1 || img.Volumes[0].SizeMiB != 16 {
		t.Fatalf("unexpected volumes: %+v", img.Volumes)
	}
	data, err := img.vmConfig("", testShape)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg["network-interfaces"]; ok {
		t.Error("network-interfaces should be removed")
	}
	if _, ok := cfg["machine-config"]; !ok {
		t.Error("machine-config should be kept")
	}
}

func TestVMConfigHugePages(t *testing.T) {
	img, err := LoadImage(writeImage(t, `{
		"firecracker": "/fc",
		"config": {"machine-config": {"vcpu_count": 2, "mem_size_mib": 4096}},
		"volumes": []
	}`))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		hugePages string
		want      int
	}{
		{"", 0},
		{"None", 0},
		{"2M", 2048},
	}
	for _, c := range cases {
		data, err := img.vmConfig(c.hugePages, testShape)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := hugePagesFor(p)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("huge_pages %q: got %d pages, want %d", c.hugePages, got, c.want)
		}
	}
}

func TestVMConfigKeepsNetworkWithImageNetwork(t *testing.T) {
	img, err := LoadImage(writeImage(t, `{
		"firecracker": "/fc",
		"config": {"machine-config": {}, "network-interfaces": [{"iface_id": "eth0", "host_dev_name": "sbx-tap0"}]},
		"volumes": [],
		"network": {"tap": "sbx-tap0", "hostAddress": "172.16.0.1/30"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	data, err := img.vmConfig("", testShape)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg["network-interfaces"]; !ok {
		t.Error("network-interfaces should be kept when the image defines a network")
	}
}

func TestLoadImageRejectsInvalidNetwork(t *testing.T) {
	for _, nw := range []string{
		`{"tap": "", "hostAddress": "172.16.0.1/30"}`,
		`{"tap": "a-very-long-tap-name", "hostAddress": "172.16.0.1/30"}`,
		`{"tap": "sbx-tap0", "hostAddress": "172.16.0.1"}`,
	} {
		p := writeImage(t, `{"firecracker": "/fc", "config": {}, "volumes": [], "network": `+nw+`}`)
		if _, err := LoadImage(p); err == nil {
			t.Errorf("network %s: expected error", nw)
		}
	}
}

func TestLinkAddrsAndInterfaceNames(t *testing.T) {
	cases := []struct {
		index      int
		host, peer string
	}{
		{1, "10.200.0.5", "10.200.0.6"},
		{64, "10.200.1.1", "10.200.1.2"},
		{maxNetIndex, "10.200.255.253", "10.200.255.254"},
	}
	for _, c := range cases {
		host, peer := linkAddrs(c.index)
		if host.String() != c.host || peer.String() != c.peer {
			t.Errorf("linkAddrs(%d) = %s, %s, want %s, %s", c.index, host, peer, c.host, c.peer)
		}
		if !linkNet.Contains(host) || !linkNet.Contains(peer) {
			t.Errorf("linkAddrs(%d) outside %s", c.index, linkNet)
		}
	}
	id := newID("vm")
	for _, name := range []string{netnsName(id), hostVethName(id)} {
		if len(name) > 15 {
			t.Errorf("interface name %q exceeds IFNAMSIZ", name)
		}
	}
}

func TestLoadImageRejectsVolumePathOutsideVMDir(t *testing.T) {
	for _, name := range []string{"../x.img", "a/b.img", "..", ""} {
		p := writeImage(t, fmt.Sprintf(`{"firecracker": "/fc", "config": {}, "volumes": [{"image": %q, "size": 1}]}`, name))
		if _, err := LoadImage(p); err == nil {
			t.Errorf("volume %q: expected error", name)
		}
	}
}

func TestValidID(t *testing.T) {
	cases := []struct {
		prefix, id string
		want       bool
	}{
		{"vm", newID("vm"), true},
		{"snap", newID("snap"), true},
		{"vm", newID("snap"), false},
		{"vm", "vm-0123456g", false},
		{"vm", "vm-../../etc", false},
		{"vm", "dev", false},
	}
	for _, c := range cases {
		if got := validID(c.prefix, c.id); got != c.want {
			t.Errorf("validID(%q, %q) = %v, want %v", c.prefix, c.id, got, c.want)
		}
	}
}

// Firecrackerのhybrid vsock UDSの応答を模倣
func fakeVsock(t *testing.T, wantPort uint32, status string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "v.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				br := bufio.NewReader(conn)
				line, _ := br.ReadString('\n')
				if strings.TrimSpace(line) != fmt.Sprintf("CONNECT %d", wantPort) {
					return
				}
				fmt.Fprint(conn, "OK 1073741824\n")
				req, _ := br.ReadString('\n')
				if !strings.HasPrefix(req, "GET /json/version ") {
					return
				}
				fmt.Fprintf(conn, "HTTP/1.1 %s\r\nContent-Length: 2\r\n\r\n{}", status)
			}()
		}
	}()
	return sock
}

func TestProbeHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !probeHTTP(ctx, fakeVsock(t, 9222, "200 OK"), 9222, "/json/version") {
		t.Error("expected ready for 200")
	}
	if probeHTTP(ctx, fakeVsock(t, 9222, "503 Service Unavailable"), 9222, "/json/version") {
		t.Error("expected not ready for 503")
	}
	if probeHTTP(ctx, fakeVsock(t, 8080, "200 OK"), 9222, "/json/version") {
		t.Error("expected not ready when port is refused")
	}
	if probeHTTP(ctx, filepath.Join(t.TempDir(), "missing.sock"), 9222, "/json/version") {
		t.Error("expected not ready for missing socket")
	}
}

func TestBaseKeyChangesWithImageAndHugePages(t *testing.T) {
	img, err := LoadImage(writeImage(t, `{"firecracker": "/fc", "config": {"machine-config": {}}, "volumes": []}`))
	if err != nil {
		t.Fatal(err)
	}
	key := func(img *Image, hugePages string) string {
		k, err := (&Manager{img: img, opts: Options{HugePages: hugePages}}).baseKey(Shape{VCPUs: 2, MemoryMiB: 4096})
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	k := key(img, "2M")
	if k != key(img, "2M") {
		t.Error("key is not stable")
	}
	if k == key(img, "None") {
		t.Error("key ignores huge pages")
	}
	other := *img
	other.Firecracker = "/other/fc"
	if k == key(&other, "2M") {
		t.Error("key ignores image")
	}
}

func TestCompareSamples(t *testing.T) {
	now := time.Now()
	prev := &activitySample{pid: 10, at: now, cpuBusy: 100, cpuTotal: 1000, netBytes: 5000}
	s := func(pid int, busy, total, net uint64) *activitySample {
		return &activitySample{pid: pid, at: now.Add(30 * time.Second), cpuBusy: busy, cpuTotal: total, netBytes: net}
	}
	cases := []struct {
		name string
		prev *activitySample
		cur  *activitySample
		idle bool
	}{
		{"idle", prev, s(10, 150, 2000, 5000+30*1024), true},
		{"no previous", nil, s(10, 150, 2000, 5000), false},
		{"restarted", prev, s(11, 150, 2000, 5000), false},
		{"counter reset", prev, s(10, 50, 500, 5000), false},
		{"cpu busy", prev, s(10, 400, 2000, 5000), false},
		{"network busy", prev, s(10, 150, 2000, 5000+30*20*1024), false},
	}
	for _, c := range cases {
		if got := compareSamples(c.prev, c.cur); (got == "") != c.idle {
			t.Errorf("%s: reason %q", c.name, got)
		}
	}
}

func fakeImage(t *testing.T, dir, version string) string {
	t.Helper()
	fc := filepath.Join(dir, "firecracker-"+version)
	script := "#!/bin/sh\ncase \"$1\" in\n--version) printf 'Firecracker " + version + "\\n\\nexiting\\n' ;;\n--snapshot-version) echo v12.0.0 ;;\nesac\n"
	if err := os.WriteFile(fc, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "image-"+version+".json")
	img := `{"firecracker": "` + fc + `", "kernelVersion": "6.18.66", "jailPaths": ["/nix/store/aaaa-firecracker"], "config": {"machine-config": {"cpu_template": "V1N1"}}, "volumes": []}`
	if err := os.WriteFile(p, []byte(img), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func newGenManager(t *testing.T) *Manager {
	t.Helper()
	return &Manager{
		root:     t.TempDir(),
		log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		opts:     Options{GCRootDir: filepath.Join(t.TempDir(), "gcroots")},
		vms:      map[string]*vmEntry{},
		snaps:    map[string]*Snapshot{},
		gens:     map[string]*generation{},
		activity: map[string]*activity{},
	}
}

func TestImageGenerationsRegisterAndPrune(t *testing.T) {
	src := t.TempDir()
	m := newGenManager(t)
	if err := m.loadGenerations(fakeImage(t, src, "v1.0.0")); err != nil {
		t.Fatal(err)
	}
	old := m.current.info
	if old.FirecrackerVersion != "v1.0.0" || old.SnapshotFormat != "v12.0.0" || old.KernelVersion != "6.18.66" ||
		old.Arch != hostArch() || old.CPUTemplate != "V1N1" || old.StorePath != "" || len(old.ID) != 16 {
		t.Errorf("info = %+v", old)
	}

	// storeパス相当のGC root
	old.StorePath = "/nix/store/aaaa-sandbox-image"
	m.gens[old.ID].info = old
	if err := m.ensureGCRoot(old); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(m.gcRootPath(old.ID)); err != nil || target != old.StorePath {
		t.Errorf("gc root = %q, %v", target, err)
	}

	m.snaps["snap-00000001"] = &Snapshot{ID: "snap-00000001", Image: old}
	m2 := newGenManager(t)
	m2.root, m2.opts = m.root, m.opts
	m2.snaps = m.snaps
	if err := m2.loadGenerations(fakeImage(t, src, "v2.0.0")); err != nil {
		t.Fatal(err)
	}
	if len(m2.gens) != 2 || m2.current.info.ID == old.ID {
		t.Fatalf("gens = %v", m2.gens)
	}
	m2.pruneImages()
	if len(m2.ListImages()) != 2 {
		t.Error("referenced generation pruned")
	}
	st := m2.ListImages()
	if st[0].ID != old.ID || st[0].Current || st[0].Snapshots != 1 || !st[1].Current {
		t.Errorf("list = %+v", st)
	}

	delete(m2.snaps, "snap-00000001")
	m2.pruneImages()
	if _, err := os.Stat(filepath.Join(m2.imagesDir(), old.ID)); !os.IsNotExist(err) {
		t.Error("unreferenced generation kept")
	}
	if _, err := os.Lstat(m2.gcRootPath(old.ID)); !os.IsNotExist(err) {
		t.Error("gc root of unreferenced generation kept")
	}
	if _, err := m2.genOf(old); err == nil {
		t.Error("pruned generation still usable")
	}
	if _, err := m2.genOf(m2.current.info); err != nil {
		t.Errorf("current generation: %v", err)
	}
}

func TestCPUTemplate(t *testing.T) {
	cases := map[string]string{
		`{"machine-config": {}}`:                         "None",
		`{"machine-config": {"cpu_template": "T2S"}}`:    "T2S",
		`{"machine-config": {}, "cpu-config": {"x": 1}}`: "Custom",
	}
	for cfg, want := range cases {
		if got := cpuTemplate(json.RawMessage(cfg)); got != want {
			t.Errorf("%s: %q, want %q", cfg, got, want)
		}
	}
}

func TestJailUIDAndArgs(t *testing.T) {
	m := newGenManager(t)
	m.opts.JailUIDBase = 900000
	a := &vmEntry{vm: VM{ID: "vm-0000000a", UID: 900000}}
	b := &vmEntry{vm: VM{ID: "vm-0000000b"}, dir: "/var/lib/sandbox/vms/vm-0000000b"}
	m.vms[a.vm.ID], m.vms[b.vm.ID] = a, b
	if err := m.allocUID(b); err != nil || b.vm.UID != 900001 {
		t.Fatalf("uid = %d, %v", b.vm.UID, err)
	}
	gen := &generation{img: &Image{
		Firecracker: "/nix/store/aaaa-firecracker/bin/firecracker",
		JailPaths:   []string{"/nix/store/aaaa-firecracker", "/nix/store/bbbb-glibc"},
		Network:     &ImageNetwork{Tap: "sbx-tap0", HostAddress: "172.16.0.1/30"},
	}}
	args, err := m.jailArgs(b, gen, []string{"--api-sock", "api.sock"})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	want := JailExecCommand + " -src /var/lib/sandbox/vms/vm-0000000b -root " + m.root + "/jail/firecracker/vm-0000000b/root" +
		" -bind /nix/store/aaaa-firecracker -bind /nix/store/bbbb-glibc -- /nix/store/aaaa-firecracker/bin/jailer" +
		" --id vm-0000000b --exec-file /nix/store/aaaa-firecracker/bin/firecracker --uid 900001 --gid 900001" +
		" --chroot-base-dir " + m.root + "/jail --cgroup-version 2 --new-pid-ns --netns /run/netns/sbx-0000000b -- --api-sock api.sock"
	if got != want {
		t.Errorf("args\n got %s\nwant %s", got, want)
	}
}

func mkHibernation(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, vmStateFile), []byte("state"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverHibernationWithoutProcess(t *testing.T) {
	m := newGenManager(t)
	e := &vmEntry{vm: VM{ID: "vm-0000000c"}, dir: t.TempDir()}
	base := e.hibernatePath()
	mkHibernation(t, base+tmpSuffix)
	mkHibernation(t, base+resumingSuffix)
	mkHibernation(t, base+pendingSuffix)
	if err := m.recoverHibernation(e); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{base + tmpSuffix, base + resumingSuffix, base + pendingSuffix} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s kept", filepath.Base(p))
		}
	}
	if !e.hibernated() {
		t.Error("pending hibernation not completed")
	}
}

func fakeFirecracker(t *testing.T, dir, state string) {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(dir, apiSocket))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id": "x", "state": %q}`, state)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
}

func TestAbortWake(t *testing.T) {
	for state, keep := range map[string]bool{"Paused": true, "Running": false} {
		t.Run(state, func(t *testing.T) {
			m := newGenManager(t)
			m.hugeUsed = map[string]int{}
			e := &vmEntry{vm: VM{ID: "vm-0000000d"}, dir: t.TempDir()}
			fakeFirecracker(t, e.dir, state)
			resuming := e.hibernatePath() + resumingSuffix
			mkHibernation(t, resuming)
			m.abortWake(e, resuming)
			if e.hibernated() != keep {
				t.Errorf("hibernated = %v, want %v", e.hibernated(), keep)
			}
			if _, err := os.Stat(resuming); !os.IsNotExist(err) {
				t.Error("resuming directory kept")
			}
		})
	}
}

var testShape = Shape{VCPUs: 2, MemoryMiB: 4096}

func TestShapes(t *testing.T) {
	got, err := ParseShapes("2x4096, 4x8192")
	if err != nil || len(got) != 2 || got[1] != (Shape{VCPUs: 4, MemoryMiB: 8192}) {
		t.Fatalf("parse = %v, %v", got, err)
	}
	for _, bad := range []string{"4", "0x4096", "2x64", "2x4097", "ax4096"} {
		if _, err := ParseShapes(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	img, err := LoadImage(writeImage(t, `{"firecracker": "/fc", "config": {"machine-config": {"vcpu_count": 2, "mem_size_mib": 4096}}, "volumes": []}`))
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{img: img, opts: Options{Shapes: []Shape{{VCPUs: 2, MemoryMiB: 4096}, {VCPUs: 4, MemoryMiB: 8192}}}}
	if s := m.allowedShapes(); len(s) != 2 || s[0] != testShape {
		t.Errorf("allowed = %v", s)
	}
	if s, err := m.resolveShape(CreateOptions{}); err != nil || s != testShape {
		t.Errorf("default = %v, %v", s, err)
	}
	if _, err := m.resolveShape(CreateOptions{Shape: &Shape{VCPUs: 8, MemoryMiB: 8192}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unlisted shape: %v", err)
	}
	cfg, err := img.vmConfig("2M", Shape{VCPUs: 4, MemoryMiB: 8192})
	if err != nil {
		t.Fatal(err)
	}
	if s, err := configShape(cfg); err != nil || s != (Shape{VCPUs: 4, MemoryMiB: 8192}) {
		t.Errorf("config shape = %v, %v", s, err)
	}
	k1, _ := m.baseKey(testShape)
	k2, _ := m.baseKey(Shape{VCPUs: 4, MemoryMiB: 8192})
	if k1 == k2 {
		t.Error("base key ignores shape")
	}
}

func TestIdleTimeoutOf(t *testing.T) {
	m := &Manager{opts: Options{IdleHibernate: 30 * time.Minute}}
	zero, five := 0, 300
	if m.idleTimeoutOf(VM{}) != 30*time.Minute || m.idleTimeoutOf(VM{IdleTimeout: &zero}) != 0 || m.idleTimeoutOf(VM{IdleTimeout: &five}) != 5*time.Minute {
		t.Error("idle timeout resolution")
	}
	neg, big := -1, 8*24*3600
	if validateIdleTimeout(&neg) == nil || validateIdleTimeout(&big) == nil || validateIdleTimeout(&five) != nil || validateIdleTimeout(nil) != nil {
		t.Error("idle timeout validation")
	}
}

func TestCgroupArgs(t *testing.T) {
	m := newGenManager(t)
	m.opts.CgroupParent = "sandbox"
	for _, huge := range []string{"2M", "None"} {
		high, max := (2048+512)<<20, (2048+1536)<<20
		e := &vmEntry{vm: VM{ID: "vm-0000000e", Shape: Shape{VCPUs: 2, MemoryMiB: 2048}}, dir: t.TempDir()}
		cfg := `{"machine-config": {"vcpu_count": 2, "mem_size_mib": 2048, "huge_pages": "` + huge + `"}}`
		if err := os.WriteFile(filepath.Join(e.dir, configFile), []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
		args, err := m.cgroupArgs(e)
		if err != nil {
			t.Fatal(err)
		}
		want := "--parent-cgroup sandbox --cgroup cpu.max=200000 100000 --cgroup memory.high=" + strconv.Itoa(high) +
			" --cgroup memory.max=" + strconv.Itoa(max) + " --cgroup pids.max=128"
		if got := strings.Join(args, " "); got != want {
			t.Errorf("huge_pages %s:\n got %s\nwant %s", huge, got, want)
		}
	}
	m.opts.CgroupParent = ""
	if args, err := m.cgroupArgs(&vmEntry{}); err != nil || args != nil {
		t.Errorf("disabled: %v, %v", args, err)
	}
}

func TestPIDRunning(t *testing.T) {
	if !pidRunning(os.Getpid()) {
		t.Error("own pid not running")
	}
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	for deadline := time.Now().Add(5 * time.Second); pidRunning(pid); {
		if time.Now().After(deadline) {
			t.Fatal("exited child still running")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cmd.Wait()
	if pidRunning(pid) {
		t.Error("reaped pid running")
	}
}
