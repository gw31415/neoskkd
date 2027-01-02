package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"
)

// labeledGoroutines counts only goroutines descended from the labeled
// serveConn calls, not unrelated runtime or test goroutines.
func labeledGoroutines(t *testing.T, label string) int {
	t.Helper()
	var b bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&b, 1); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, group := range strings.Split(b.String(), "\n\n") {
		if !strings.Contains(group, fmt.Sprintf("# labels: {\"connection-lifecycle\":%q}", label)) {
			continue
		}
		lines := strings.Split(group, "\n")
		var fields []string
		for i, line := range lines {
			if strings.HasPrefix(line, "# labels: ") && i > 0 {
				fields = strings.Fields(lines[i-1])
				break
			}
		}
		if len(fields) == 0 {
			t.Fatalf("invalid goroutine profile group: %q", group)
		}
		n, err := strconv.Atoi(fields[0])
		if err != nil {
			t.Fatalf("invalid goroutine profile group: %q", group)
		}
		count += n
	}
	return count
}

func awaitLifecycle(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

type failWriteConn struct{ net.Conn }

func (c failWriteConn) Write([]byte) (int, error) { return 0, errors.New("test write failure") }

func TestConnectionWaitersStop(t *testing.T) {
	for _, mode := range []string{"disconnect", "write-error"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			const n = 8
			clients := make([]net.Conn, n)
			done := make([]chan struct{}, n)
			for i := range n {
				server, client := net.Pipe()
				clients[i] = client
				t.Cleanup(func() { client.Close() })
				done[i] = make(chan struct{})
				go func(i int) {
					pprof.Do(ctx, pprof.Labels("connection-lifecycle", mode), func(ctx context.Context) {
						var c net.Conn = server
						if mode == "write-error" {
							c = failWriteConn{server}
						}
						new(Engine).serveConn(ctx, c)
					})
					close(done[i])
				}(i)
			}
			// A response on each connection establishes that all handlers are
			// active at once before any client disconnects.
			if mode == "disconnect" {
				for _, c := range clients {
					if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
						t.Fatal(err)
					}
					if _, err := io.WriteString(c, "{\"op\":\"health\"}\n"); err != nil {
						t.Fatal(err)
					}
					if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
						t.Fatal(err)
					}
				}
			}
			// Wait for every handler to return before checking its descendants.
			for _, c := range clients {
				if mode == "disconnect" {
					if err := c.Close(); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := c.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
						t.Fatal(err)
					}
					if _, err := io.WriteString(c, "{\"op\":\"health\"}\n"); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, d := range done {
				awaitLifecycle(t, d, "connection handler")
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				if n := labeledGoroutines(t, mode); n == 0 {
					break
				} else if time.Now().After(deadline) {
					t.Fatalf("%d connection goroutines remain after handlers returned", n)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestServeCancelClosesOpenConnections(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- new(Engine).Serve(ctx, l) }()
	const n = 4
	clients := make([]net.Conn, 0, n)
	for range n {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, c)
		t.Cleanup(func() { c.Close() })
		if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(c, "{\"op\":\"health\"}\n"); err != nil {
			t.Fatal(err)
		}
		if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	for _, c := range clients {
		var b [1]byte
		if _, err := c.Read(b[:]); !errors.Is(err, io.EOF) {
			t.Errorf("read after cancellation: got %v, want EOF", err)
		}
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancellation")
	}
}
