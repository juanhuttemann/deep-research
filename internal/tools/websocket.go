package tools

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
)

// wsConn is the client half of a WebSocket (RFC 6455), only as much as the
// DevTools protocol needs: masked text messages out, messages in (possibly
// fragmented), pings answered. It talks to nothing but the browser a read
// started on the loopback interface, so it has no TLS, extensions or
// subprotocols, and no module to add to the binary for them.
type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	// unwatch stops the close dialWebSocket set to follow ctx.
	unwatch func() bool
	// ctx is the context dialWebSocket watched; ctxEnded marks that its
	// AfterFunc closed the connection before a child context saw it.
	ctx      context.Context
	ctxEnded atomic.Bool
}

// wsGUID is the constant RFC 6455 mixes into the handshake's accept key.
const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// wsMessageLimit caps one incoming message. The largest is a rendered
// page's markup (renderedLimit), sent as JSON, which escapes it.
const wsMessageLimit = 4 * renderedLimit

// errWSClosed is the browser closing the connection.
var errWSClosed = errors.New("websocket closed")

const (
	wsContinuation = 0x0
	wsText         = 0x1
	wsBinary       = 0x2
	wsClose        = 0x8
	wsPing         = 0x9
	wsPong         = 0xA
)

// dialWebSocket opens raw, a ws:// URL on the loopback interface. The
// connection is closed when ctx ends, so a browser that stops answering
// ends the read when its time is up. It is closed rather than given ctx's
// deadline: a deadline could fire a moment before ctx reports it is done,
// and the read would take its own timeout for the browser going away.
func dialWebSocket(ctx context.Context, raw string) (*wsConn, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("websocket: %w", err)
	}
	if u.Scheme != "ws" || !loopbackHost(u.Hostname()) {
		return nil, fmt.Errorf("websocket: %q is not a local debugging endpoint", raw)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("websocket: %w", err)
	}
	ws := &wsConn{conn: conn, br: bufio.NewReader(conn), ctx: ctx}
	ws.unwatch = context.AfterFunc(ctx, func() {
		ws.ctxEnded.Store(true)
		_ = conn.Close()
	})
	if err := ws.handshake(u); err != nil {
		_ = ws.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return ws, nil
}

// loopbackHost reports a host that names this machine's loopback interface.
func loopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// handshake upgrades the connection. No Origin header is sent: the browser
// refuses a debugging connection that carries one it was not told to allow.
func (w *wsConn) handshake(u *url.URL) error {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	key := base64.StdEncoding.EncodeToString(nonce)
	req := "GET " + u.RequestURI() + " HTTP/1.1\r\nHost: " + u.Host +
		"\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: " + key +
		"\r\nSec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(w.conn, req); err != nil {
		return fmt.Errorf("websocket: %w", err)
	}
	resp, err := http.ReadResponse(w.br, nil)
	if err != nil {
		return fmt.Errorf("websocket: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("websocket: handshake answered %s", resp.Status)
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	if resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		return errors.New("websocket: handshake accept key does not match")
	}
	return nil
}

// WriteText sends one text message.
func (w *wsConn) WriteText(p []byte) error { return w.writeFrame(wsText, p) }

// writeFrame sends one final frame, masked as a client must.
func (w *wsConn) writeFrame(op byte, payload []byte) error {
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|op)
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 0x80|126)
		hdr = binary.BigEndian.AppendUint16(hdr, uint16(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	hdr = append(hdr, mask[:]...)
	frame := make([]byte, len(hdr)+len(payload))
	copy(frame, hdr)
	for i, b := range payload {
		frame[len(hdr)+i] = b ^ mask[i%4]
	}
	w.wmu.Lock()
	defer w.wmu.Unlock()
	_, err := w.conn.Write(frame)
	return w.connError(err)
}

func (w *wsConn) connError(err error) error {
	if err != nil && w.ctxEnded.Load() {
		if cerr := w.ctx.Err(); cerr != nil {
			return cerr
		}
	}
	return err
}

// ReadMessage returns the next whole data message, answering pings on the
// way. A control frame may arrive between a message's fragments.
func (w *wsConn) ReadMessage() ([]byte, error) {
	var msg []byte
	for {
		fin, op, payload, err := w.readFrame()
		if err != nil {
			return nil, w.connError(err)
		}
		switch op {
		case wsClose:
			return nil, errWSClosed
		case wsPing:
			if err := w.writeFrame(wsPong, payload); err != nil {
				return nil, err
			}
		case wsPong:
		case wsText, wsBinary, wsContinuation:
			if msg = append(msg, payload...); len(msg) > wsMessageLimit {
				return nil, errors.New("websocket: message exceeds its limit")
			}
			if fin {
				return msg, nil
			}
		default:
			return nil, fmt.Errorf("websocket: unknown opcode %d", op)
		}
	}
}

// readFrame reads one frame, unmasking it if the peer masked it.
func (w *wsConn) readFrame() (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(w.br, h[:]); err != nil {
		return false, 0, nil, err
	}
	fin, op = h[0]&0x80 != 0, h[0]&0x0f
	n, err := w.frameLength(h[1] & 0x7f)
	if err != nil {
		return false, 0, nil, err
	}
	var mask [4]byte
	masked := h[1]&0x80 != 0
	if masked {
		if _, err = io.ReadFull(w.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(w.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, op, payload, nil
}

// frameLength reads the payload length the 7-bit field announces.
func (w *wsConn) frameLength(short byte) (uint64, error) {
	n := uint64(short)
	switch short {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(w.br, b[:]); err != nil {
			return 0, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(w.br, b[:]); err != nil {
			return 0, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > wsMessageLimit {
		return 0, errors.New("websocket: frame exceeds its limit")
	}
	return n, nil
}

// Close closes the connection; a read blocked on it returns.
func (w *wsConn) Close() error {
	w.unwatch()
	return w.conn.Close()
}
