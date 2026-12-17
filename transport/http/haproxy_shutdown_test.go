//go:build haproxy

package http

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
)

// Test fixture only: accepts the two exact loopback TCP4 frames sent by
// testdata/shutdown-haproxy.cfg. Never expose a PROXY listener to untrusted peers.
type proxyListener struct {
	net.Listener
	frames chan int
}

func (l proxyListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &proxyConn{Conn: c, r: bufio.NewReader(c), frames: l.frames}, nil
}

type proxyConn struct {
	net.Conn
	r      *bufio.Reader
	frames chan int
	once   sync.Once
	err    error
}

func (c *proxyConn) Read(buf []byte) (int, error) {
	c.once.Do(func() {
		version, err := c.header()
		c.err = err
		if err == nil {
			c.frames <- version
		}
	})
	if c.err != nil {
		return 0, c.err
	}
	return c.r.Read(buf)
}

func (c *proxyConn) header() (int, error) {
	first, e := c.r.Peek(1)
	if e != nil {
		return 0, e
	}
	if first[0] == 'P' {
		line, e := c.r.ReadString('\n')
		if e != nil {
			return 0, e
		}
		var src int
		if _, e = fmt.Sscanf(line, "PROXY TCP4 127.0.0.1 127.0.0.1 %d 19081\r\n", &src); e != nil || src <= 0 {
			return 0, errors.New("unexpected v1 header")
		}
		return 1, nil
	}
	var frame [28]byte
	if _, e = io.ReadFull(c.r, frame[:]); e != nil {
		return 0, e
	}
	if !bytes.Equal(frame[:16], []byte("\r\n\r\n\x00\r\nQUIT\n\x21\x11\x00\x0c")) ||
		!net.IP(frame[16:20]).IsLoopback() || !net.IP(frame[20:24]).IsLoopback() || binary.BigEndian.Uint16(frame[26:]) != 19082 {
		return 0, errors.New("unexpected v2 header")
	}
	return 2, nil
}

func TestHAProxyShutdown(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	ln, err := net.Listen("tcp4", "127.0.0.1:19080")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	frames := make(chan int, 8)
	ready := make(chan struct{}, 2)
	p := NewServerParticipant(nil)
	srv := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: p.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, e := websocket.Accept(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer ws.CloseNow()
		if e = runtime.BeforeCancel(r.Context(), func(context.Context) { _ = ws.Close(websocket.StatusGoingAway, "rolling shutdown") }); e != nil {
			t.Error(e)
			return
		}
		ready <- struct{}{}
		<-r.Context().Done()
	}))}
	p.Attach(srv)
	defer srv.Close()
	defer p.Cancel()
	serving := make(chan error, 1)
	go func() { serving <- srv.Serve(proxyListener{ln, frames}) }()
	var peers []*websocket.Conn
	for v := 1; v <= 2; v++ {
		ws, _, e := websocket.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:1908%d/control", v), nil)
		if e != nil {
			t.Fatal(e)
		}
		defer ws.CloseNow()
		peers = append(peers, ws)
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if got := <-frames; got != v {
			t.Fatalf("PROXY v%d received for v%d", got, v)
		}
	}
	if err = p.Quiesce(ctx); err != nil {
		t.Fatal(err)
	}
	for v := 1; v <= 2; v++ {
		_, resp, e := websocket.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:1908%d/control", v), nil)
		if e == nil || resp == nil || resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "1" {
			t.Fatalf("PROXY v%d response %v error %v", v, resp, e)
		}
		resp.Body.Close()
	}
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if !errors.Is(p.Drain(short), context.DeadlineExceeded) {
		t.Fatal("upgrade lost during shutdown")
	}
	cancelled := make(chan struct{})
	go func() { p.Cancel(); close(cancelled) }()
	for _, ws := range peers {
		_, _, err = ws.Read(ctx)
		var ce websocket.CloseError
		if !errors.As(err, &ce) || ce.Code != 1001 || ce.Reason != "rolling shutdown" {
			t.Fatal(err)
		}
	}
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err = p.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-serving; !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
}

func TestHAProxyIncompleteHeader(t *testing.T) {
	for _, prefix := range []string{"PROXY TCP4 127.", "\r\n\r\n\x00\r\nQUIT\n\x21"} {
		ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
		g := runtime.NewWorkGroup()
		work, finish, e := g.Enter(ctx)
		if e != nil {
			t.Fatal(e)
		}
		client, server := net.Pipe()
		result := make(chan error, 1)
		go func() {
			defer finish()
			defer server.Close()
			interrupt := context.AfterFunc(work, func() { server.Close() })
			defer interrupt()
			c := proxyConn{Conn: server, r: bufio.NewReader(server)}
			_, err := c.header()
			result <- err
		}()
		if _, e = io.WriteString(client, prefix); e != nil {
			t.Fatal(e)
		}
		_ = g.Quiesce(ctx)
		g.Cancel()
		if e = g.Drain(ctx); e != nil {
			t.Fatal(e)
		}
		if e = <-result; e == nil {
			t.Fatal("accepted incomplete header")
		}
		client.Close()
		stop()
	}
}
