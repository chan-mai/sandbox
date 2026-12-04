package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// handshake応答後の先読み分保持
type vsockConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *vsockConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func DialVsock(ctx context.Context, udsPath string, port uint32) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", udsPath)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %d\n", port); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("vsock handshake: %w", err)
	}
	if !strings.HasPrefix(line, "OK ") {
		conn.Close()
		return nil, fmt.Errorf("vsock handshake: unexpected reply %q", strings.TrimSpace(line))
	}
	conn.SetDeadline(time.Time{})
	return &vsockConn{Conn: conn, r: br}, nil
}

// ゲストエージェント経由でゲスト内127.0.0.1:portへ接続
func DialGuestTCP(ctx context.Context, udsPath string, port int) (net.Conn, error) {
	conn, err := DialVsock(ctx, udsPath, AgentPort)
	if err != nil {
		return nil, err
	}
	vc := conn.(*vsockConn)
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	if _, err := fmt.Fprintf(conn, "GET /forward?port=%d HTTP/1.1\r\nHost: agent\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n", port); err != nil {
		conn.Close()
		return nil, err
	}
	resp, err := http.ReadResponse(vc.r, nil)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("guest forward: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		conn.Close()
		return nil, fmt.Errorf("guest forward to port %d: %s: %s", port, resp.Status, strings.TrimSpace(string(body)))
	}
	conn.SetDeadline(time.Time{})
	return vc, nil
}

// in: nil時は本文なし
func doJSON(ctx context.Context, udsPath string, port uint32, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://localhost"+path, body)
	if err != nil {
		return err
	}
	conn, err := DialVsock(ctx, udsPath, port)
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	if err := req.Write(conn); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func probeHTTP(ctx context.Context, udsPath string, port uint32, path string) bool {
	conn, err := DialVsock(ctx, udsPath, port)
	if err != nil {
		return false
	}
	br := bufio.NewReader(conn)
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	req, err := http.NewRequest(http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return false
	}
	if err := req.Write(conn); err != nil {
		return false
	}
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
