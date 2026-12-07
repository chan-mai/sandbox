package egress

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

const (
	maxLogSize  = 8 << 20
	MaxLogLimit = 1000
)

type LogEntry struct {
	Time time.Time `json:"time"`
	// http, https, tls, dns, tcp, udp, icmp
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	// tcp, udpの宛先ポート
	Port int `json:"port,omitempty"`
	// HTTPメソッド, DNSの問い合わせ種別, ICMPタイプ
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
	// allow, deny
	Decision   string `json:"decision"`
	Credential string `json:"credential,omitempty"`
	Status     int    `json:"status,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type auditLog struct {
	mu     sync.Mutex
	path   string
	f      *os.File
	size   int64
	closed bool
}

func newAuditLog(path string) *auditLog { return &auditLog{path: path} }

// 上限超過時は1世代のみ保持
func (a *auditLog) write(e LogEntry) {
	if a == nil || a.path == "" {
		return
	}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	b = append(b, '\n')
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	if a.f == nil {
		f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		st, _ := f.Stat()
		a.f, a.size = f, st.Size()
	}
	if a.size+int64(len(b)) > maxLogSize {
		a.f.Close()
		a.f = nil
		os.Rename(a.path, a.path+".1")
		f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return
		}
		a.f, a.size = f, 0
	}
	n, _ := a.f.Write(b)
	a.size += int64(n)
}

func (a *auditLog) close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	if a.f != nil {
		a.f.Close()
		a.f = nil
	}
}

// 古い順, 末尾limit件
func ReadLogs(path string, limit int) ([]LogEntry, error) {
	if limit <= 0 || limit > MaxLogLimit {
		limit = MaxLogLimit
	}
	out := []LogEntry{}
	for _, p := range []string{path + ".1", path} {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var e LogEntry
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				out = append(out, e)
			}
		}
		if len(out) > limit {
			out = append(out[:0], out[len(out)-limit:]...)
		}
	}
	return out, nil
}
