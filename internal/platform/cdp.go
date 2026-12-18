package platform

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CDPTab represents a single debuggable browser page exposed by Chrome/Opera/Edge DevTools Protocol.
type CDPTab struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// ListCDPTabs queries the local DevTools HTTP endpoint (default port 9222) for open page targets.
func ListCDPTabs(ctx context.Context, port int) ([]CDPTab, error) {
	if port <= 0 {
		port = 9222
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/json/list", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CDP not reachable on 127.0.0.1:%d (launch Opera/Chrome/Edge with --remote-debugging-port=%d): %w", port, port, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CDP returned HTTP %d", resp.StatusCode)
	}
	var all []CDPTab
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil {
		return nil, fmt.Errorf("decoding CDP tab list: %w", err)
	}
	var pages []CDPTab
	for _, t := range all {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			pages = append(pages, t)
		}
	}
	return pages, nil
}

// EvalCDP executes a JavaScript expression inside a background browser tab via CDP Runtime.evaluate
// without focusing the window or touching the mouse/keyboard.
func EvalCDP(ctx context.Context, wsURL string, expression string, awaitPromise bool) (any, error) {
	conn, br, err := dialWS(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	reqID := 1
	payload, err := json.Marshal(map[string]any{
		"id":     reqID,
		"method": "Runtime.evaluate",
		"params": map[string]any{
			"expression":    expression,
			"returnByValue": true,
			"awaitPromise":  awaitPromise,
		},
	})
	if err != nil {
		return nil, err
	}
	if err := writeWSFrame(conn, 0x1, payload); err != nil {
		return nil, fmt.Errorf("sending CDP request: %w", err)
	}

	for {
		op, data, err := readWSFrame(br)
		if err != nil {
			return nil, fmt.Errorf("reading CDP response: %w", err)
		}
		if op == 0x9 { // Ping -> Pong
			_ = writeWSFrame(conn, 0xA, data)
			continue
		}
		if op == 0x8 { // Close
			return nil, errors.New("CDP websocket closed before response")
		}
		if op != 0x1 && op != 0x2 {
			continue
		}
		var resp struct {
			ID     int `json:"id"`
			Result struct {
				Result struct {
					Type        string `json:"type"`
					Value       any    `json:"value"`
					Description string `json:"description"`
				} `json:"result"`
				ExceptionDetails *struct {
					Text string `json:"text"`
				} `json:"exceptionDetails"`
			} `json:"result"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			continue
		}
		if resp.ID != reqID {
			continue
		}
		if resp.Error != nil {
			return nil, errors.New(resp.Error.Message)
		}
		if resp.Result.ExceptionDetails != nil {
			return nil, fmt.Errorf("JS exception: %s", resp.Result.ExceptionDetails.Text)
		}
		if resp.Result.Result.Value != nil {
			return resp.Result.Result.Value, nil
		}
		if resp.Result.Result.Description != "" {
			return resp.Result.Result.Description, nil
		}
		return resp.Result.Result.Type, nil
	}
}

func dialWS(ctx context.Context, rawURL string) (net.Conn, *bufio.Reader, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, nil, err
	}
	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	wsKey := base64.StdEncoding.EncodeToString(keyBytes)

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	handshake := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, wsKey,
	)
	if _, err := conn.Write([]byte(handshake)); err != nil {
		conn.Close()
		return nil, nil, err
	}

	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		conn.Close()
		return nil, nil, fmt.Errorf("websocket upgrade failed: %q (%v)", strings.TrimSpace(statusLine), err)
	}

	h := sha1.New()
	h.Write([]byte(wsKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	expectedAccept := base64.StdEncoding.EncodeToString(h.Sum(nil))
	gotAccept := ""
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if idx := strings.IndexByte(line, ':'); idx > 0 {
			k := strings.TrimSpace(line[:idx])
			v := strings.TrimSpace(line[idx+1:])
			if strings.EqualFold(k, "Sec-WebSocket-Accept") {
				gotAccept = v
			}
		}
	}
	if gotAccept != expectedAccept {
		conn.Close()
		return nil, nil, errors.New("websocket accept key mismatch")
	}
	return conn, br, nil
}

func writeWSFrame(w io.Writer, opcode byte, payload []byte) error {
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	n := len(payload)

	var hdr []byte
	hdr = append(hdr, 0x80|(opcode&0x0F))
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 65535:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		var b8 [8]byte
		binary.BigEndian.PutUint64(b8[:], uint64(n))
		hdr = append(hdr, b8[:]...)
	}
	hdr = append(hdr, mask[:]...)

	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	_, err := w.Write(masked)
	return err
}

func readWSFrame(r *bufio.Reader) (byte, []byte, error) {
	var full []byte
	var firstOp byte
	for {
		h0, err := r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		h1, err := r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		fin := (h0 & 0x80) != 0
		op := h0 & 0x0F
		if firstOp == 0 {
			firstOp = op
		}
		masked := (h1 & 0x80) != 0
		plen := uint64(h1 & 0x7F)
		switch plen {
		case 126:
			var b2 [2]byte
			if _, err := io.ReadFull(r, b2[:]); err != nil {
				return 0, nil, err
			}
			plen = uint64(binary.BigEndian.Uint16(b2[:]))
		case 127:
			var b8 [8]byte
			if _, err := io.ReadFull(r, b8[:]); err != nil {
				return 0, nil, err
			}
			plen = binary.BigEndian.Uint64(b8[:])
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(r, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		chunk := make([]byte, plen)
		if _, err := io.ReadFull(r, chunk); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range chunk {
				chunk[i] ^= mask[i%4]
			}
		}
		full = append(full, chunk...)
		if fin {
			return firstOp, full, nil
		}
	}
}
