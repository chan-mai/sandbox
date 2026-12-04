package main

import (
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const forwardDialTimeout = 5 * time.Second

// ゲスト内127.0.0.1の任意ポートへの生TCP中継, HTTP Upgradeで開始
func (s *server) forward(w http.ResponseWriter, r *http.Request) {
	port, err := strconv.Atoi(r.URL.Query().Get("port"))
	if err != nil || port < 1 || port > 65535 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "port must be between 1 and 65535"})
		return
	}
	if r.Header.Get("Upgrade") != "tcp" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Upgrade: tcp header required"})
		return
	}
	backend, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), forwardDialTimeout)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "connect to guest port " + strconv.Itoa(port) + ": " + err.Error()})
		return
	}
	defer backend.Close()
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		s.log.Error("hijack forward connection", "err", err)
		return
	}
	defer conn.Close()
	if _, err := brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"); err != nil {
		return
	}
	if err := brw.Flush(); err != nil {
		return
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		// Hijack前の先読み分含む
		io.Copy(backend, brw.Reader)
		closeWrite(backend)
	})
	io.Copy(conn, backend)
	closeWrite(conn)
	wg.Wait()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite()
	}
}
