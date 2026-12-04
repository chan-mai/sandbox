package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	recordingExt          = ".mp4"
	defaultFramerate      = 15
	maxFramerate          = 60
	recordingStopTimeout  = 10 * time.Second
	recordingStartupGrace = 500 * time.Millisecond
)

type recordings struct {
	mu     sync.Mutex
	active map[string]*recordingProc
}

type recordingProc struct {
	pid int
	// 再起動前の録画はnil
	stdin     io.WriteCloser
	startedAt time.Time
	done      chan struct{}
	stderr    *limitedBuffer
}

type recordingInfo struct {
	ID        string     `json:"id"`
	Path      string     `json:"path"`
	State     string     `json:"state"`
	Size      int64      `json:"size"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

func (s *server) recordingsDir() string {
	if s.cfg.RecordingsDir != "" {
		return s.cfg.RecordingsDir
	}
	return filepath.Join(s.cfg.Home, ".local", "share", "sandbox-agent", "recordings")
}

func validRecordingID(id string) bool {
	rest, ok := strings.CutPrefix(id, "rec-")
	if !ok || len(rest) != 16 {
		return false
	}
	_, err := hex.DecodeString(rest)
	return err == nil
}

func (s *server) recordingInfo(id string) (recordingInfo, error) {
	path := filepath.Join(s.recordingsDir(), id+recordingExt)
	info := recordingInfo{ID: id, Path: path, State: "stopped"}
	if p, ok := s.desk.rec.active[id]; ok {
		info.State = "recording"
		t := p.startedAt
		info.StartedAt = &t
	}
	fi, err := os.Stat(path)
	if err != nil {
		if info.State == "recording" && errors.Is(err, fs.ErrNotExist) {
			return info, nil
		}
		return info, err
	}
	info.Size = fi.Size()
	return info, nil
}

func (s *server) startRecording(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Framerate int `json:"framerate"`
	}
	if err := decodeInput(w, r, &req); err != nil {
		s.writeError(w, err)
		return
	}
	if req.Framerate == 0 {
		req.Framerate = defaultFramerate
	}
	if req.Framerate < 1 || req.Framerate > maxFramerate {
		s.writeError(w, errBadRequest("framerate must be between 1 and "+strconv.Itoa(maxFramerate)))
		return
	}
	if err := os.MkdirAll(s.recordingsDir(), 0o755); err != nil {
		s.writeError(w, err)
		return
	}
	b := make([]byte, 8)
	rand.Read(b)
	id := "rec-" + hex.EncodeToString(b)
	path := filepath.Join(s.recordingsDir(), id+recordingExt)

	// 断片化MP4, 異常終了時の記録済み部分再生用
	cmd := exec.Command(s.cfg.FFmpeg, "-loglevel", "error",
		"-f", "x11grab", "-framerate", strconv.Itoa(req.Framerate), "-i", s.cfg.Display,
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-vf", "pad=ceil(iw/2)*2:ceil(ih/2)*2",
		"-movflags", "+frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.writeError(w, err)
		return
	}
	p := &recordingProc{stdin: stdin, startedAt: time.Now().UTC(), done: make(chan struct{}), stderr: &limitedBuffer{}}
	cmd.Stderr = p.stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		s.writeError(w, fmt.Errorf("start ffmpeg: %w", err))
		return
	}
	p.pid = cmd.Process.Pid
	s.trackRecording(id, p, func() { cmd.Wait() })
	// 入力デバイス, エンコーダの初期化失敗検出
	select {
	case <-p.done:
		os.Remove(path)
		s.writeError(w, fmt.Errorf("ffmpeg exited: %s", strings.TrimSpace(string(p.stderr.buf))))
		return
	case <-time.After(recordingStartupGrace):
	}
	s.desk.rec.mu.Lock()
	info, err := s.recordingInfo(id)
	s.desk.rec.mu.Unlock()
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *server) trackRecording(id string, p *recordingProc, wait func()) {
	s.desk.rec.mu.Lock()
	if s.desk.rec.active == nil {
		s.desk.rec.active = map[string]*recordingProc{}
	}
	s.desk.rec.active[id] = p
	s.desk.rec.mu.Unlock()
	go func() {
		wait()
		close(p.done)
		s.desk.rec.mu.Lock()
		delete(s.desk.rec.active, id)
		s.desk.rec.mu.Unlock()
	}()
}

// エージェント再起動前から継続中のffmpeg
func (s *server) adoptRecordings() {
	dir := s.recordingsDir()
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, e := range procs {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		out := args[len(args)-1]
		id, ok := strings.CutSuffix(filepath.Base(out), recordingExt)
		if args[0] != s.cfg.FFmpeg || filepath.Dir(out) != dir || !ok || !validRecordingID(id) || !processRunning(pid) {
			continue
		}
		started := time.Now().UTC()
		if fi, err := os.Stat(filepath.Join("/proc", e.Name())); err == nil {
			started = fi.ModTime().UTC()
		}
		p := &recordingProc{pid: pid, startedAt: started, done: make(chan struct{}), stderr: &limitedBuffer{}}
		// 子プロセス外, Wait不可
		s.trackRecording(id, p, func() {
			for processRunning(pid) {
				time.Sleep(200 * time.Millisecond)
			}
		})
		s.log.Info("adopted recording", "id", id, "pid", pid)
	}
}

// ゾンビは終了扱い
func processRunning(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := strings.LastIndexByte(string(stat), ')')
	return i >= 0 && i+2 < len(stat) && stat[i+2] != 'Z'
}

// q送信またはSIGINT, MP4の末尾書出し後に終了
func (p *recordingProc) stop() {
	if p.stdin != nil {
		io.WriteString(p.stdin, "q")
		p.stdin.Close()
	} else {
		syscall.Kill(p.pid, syscall.SIGINT)
	}
	select {
	case <-p.done:
		return
	case <-time.After(recordingStopTimeout):
	}
	syscall.Kill(p.pid, syscall.SIGINT)
	select {
	case <-p.done:
	case <-time.After(recordingStopTimeout):
		syscall.Kill(p.pid, syscall.SIGKILL)
		<-p.done
	}
}

func (s *server) recordingFromPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !validRecordingID(id) {
		s.writeError(w, fs.ErrNotExist)
		return "", false
	}
	return id, true
}

func (s *server) stopRecording(w http.ResponseWriter, r *http.Request) {
	id, ok := s.recordingFromPath(w, r)
	if !ok {
		return
	}
	s.desk.rec.mu.Lock()
	p := s.desk.rec.active[id]
	s.desk.rec.mu.Unlock()
	if p != nil {
		p.stop()
	}
	s.desk.rec.mu.Lock()
	info, err := s.recordingInfo(id)
	s.desk.rec.mu.Unlock()
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *server) getRecording(w http.ResponseWriter, r *http.Request) {
	id, ok := s.recordingFromPath(w, r)
	if !ok {
		return
	}
	s.desk.rec.mu.Lock()
	info, err := s.recordingInfo(id)
	s.desk.rec.mu.Unlock()
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *server) listRecordings(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.recordingsDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.writeError(w, err)
		return
	}
	s.desk.rec.mu.Lock()
	defer s.desk.rec.mu.Unlock()
	ids := map[string]bool{}
	for id := range s.desk.rec.active {
		ids[id] = true
	}
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), recordingExt); ok && validRecordingID(id) {
			ids[id] = true
		}
	}
	list := []recordingInfo{}
	for _, id := range slices.Sorted(func(yield func(string) bool) {
		for id := range ids {
			if !yield(id) {
				return
			}
		}
	}) {
		if info, err := s.recordingInfo(id); err == nil {
			list = append(list, info)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) deleteRecording(w http.ResponseWriter, r *http.Request) {
	id, ok := s.recordingFromPath(w, r)
	if !ok {
		return
	}
	s.desk.rec.mu.Lock()
	p := s.desk.rec.active[id]
	s.desk.rec.mu.Unlock()
	if p != nil {
		p.stop()
	}
	if err := os.Remove(filepath.Join(s.recordingsDir(), id+recordingExt)); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
