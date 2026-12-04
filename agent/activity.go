package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type job struct {
	PID     int    `json:"pid"`
	Command string `json:"command"`
}

type inhibitor struct {
	Who string `json:"who"`
	Why string `json:"why"`
	PID uint32 `json:"pid"`
}

// USER_HZ単位の累積値, 全CPU合計
type cpuTimes struct {
	Busy  uint64 `json:"busy"`
	Total uint64 `json:"total"`
}

type activityResponse struct {
	Jobs           []job       `json:"jobs"`
	IdleInhibitors []inhibitor `json:"idle_inhibitors"`
	CPU            cpuTimes    `json:"cpu"`
}

const maxJobCommand = 200

func (s *server) activity(w http.ResponseWriter, r *http.Request) {
	// busctl起動前に取得, busctl自身の計上防止
	jobs, err := listJobs(s.cfg.JobsCgroup, os.Getpid())
	if err != nil {
		s.writeError(w, fmt.Errorf("list jobs: %w", err))
		return
	}
	inh, err := s.cfg.Inhibitors(r.Context())
	if err != nil {
		s.writeError(w, fmt.Errorf("list inhibitors: %w", err))
		return
	}
	cpu, err := readCPUTimes("/proc/stat")
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, activityResponse{Jobs: jobs, IdleInhibitors: inh, CPU: cpu})
}

// exec, PTYの子孫プロセスはnohup後に同一cgroup残存
func listJobs(cgroupDir string, self int) ([]job, error) {
	jobs := []job{}
	err := filepath.WalkDir(cgroupDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() != "cgroup.procs" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for f := range strings.FieldsSeq(string(data)) {
			pid, err := strconv.Atoi(f)
			if err != nil || pid == self {
				continue
			}
			if cmd, ok := jobCommand(pid); ok {
				jobs = append(jobs, job{PID: pid, Command: cmd})
			}
		}
		return nil
	})
	return jobs, err
}

// 終了済み, ゾンビはfalse
func jobCommand(pid int) (string, bool) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", false
	}
	// comm内の空白, 括弧対策
	if i := bytes.LastIndexByte(stat, ')'); i < 0 || len(stat) < i+3 || stat[i+2] == 'Z' {
		return "", false
	}
	cmdline, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	cmd := strings.TrimSpace(strings.ReplaceAll(string(cmdline), "\x00", " "))
	if cmd == "" {
		comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		cmd = strings.TrimSpace(string(comm))
	}
	if len(cmd) > maxJobCommand {
		cmd = cmd[:maxJobCommand]
	}
	return cmd, true
}

func readCPUTimes(path string) (cpuTimes, error) {
	f, err := os.Open(path)
	if err != nil {
		return cpuTimes{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return cpuTimes{}, errors.New("empty " + path)
	}
	fields := strings.Fields(sc.Text())
	// cpu user nice system idle iowait irq softirq steal
	if len(fields) < 9 || fields[0] != "cpu" {
		return cpuTimes{}, fmt.Errorf("unexpected first line of %s", path)
	}
	var v [8]uint64
	for i := range v {
		n, err := strconv.ParseUint(fields[i+1], 10, 64)
		if err != nil {
			return cpuTimes{}, err
		}
		v[i] = n
	}
	busy := v[0] + v[1] + v[2] + v[5] + v[6] + v[7]
	return cpuTimes{Busy: busy, Total: busy + v[3] + v[4]}, nil
}

func busctlInhibitors(ctx context.Context) ([]inhibitor, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "busctl", "--json=short", "call",
		"org.freedesktop.login1", "/org/freedesktop/login1", "org.freedesktop.login1.Manager", "ListInhibitors").Output()
	if err != nil {
		return nil, err
	}
	return parseInhibitors(out)
}

// ListInhibitorsの戻り値a(ssssuu): what, who, why, mode, uid, pid
func parseInhibitors(data []byte) ([]inhibitor, error) {
	var res struct {
		Data [][][]any `json:"data"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, err
	}
	out := []inhibitor{}
	if len(res.Data) == 0 {
		return out, nil
	}
	for _, t := range res.Data[0] {
		if len(t) != 6 {
			return nil, fmt.Errorf("unexpected inhibitor tuple %v", t)
		}
		what, _ := t[0].(string)
		mode, _ := t[3].(string)
		if mode != "block" || !strings.Contains(":"+what+":", ":idle:") {
			continue
		}
		who, _ := t[1].(string)
		why, _ := t[2].(string)
		pid, _ := t[5].(float64)
		out = append(out, inhibitor{Who: who, Why: why, PID: uint32(pid)})
	}
	return out, nil
}

func selfCgroup() (string, error) {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return filepath.Join("/sys/fs/cgroup", p), nil
		}
	}
	return "", errors.New("cgroup v2 path not found in /proc/self/cgroup")
}
