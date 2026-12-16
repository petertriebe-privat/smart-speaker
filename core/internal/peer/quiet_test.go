package peer

import (
	"context"
	"net"
	"testing"
	"time"
)

// On a server in the internet no port is opened, neither for datagrams nor for calls.
func TestQuiet(t *testing.T) {
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	probe.Close()
	s := New("0123456789abcdef", port-1, []string{"127.0.0.1"})
	s.Quiet = true
	s.SetRemote("127.0.0.1:1")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	time.Sleep(200 * time.Millisecond)
	if c, err := net.DialTimeout("tcp4", probe.Addr().String(), time.Second); err == nil {
		c.Close()
		t.Error("the port for calls is open")
	}
	s.mu.Lock()
	if s.conn != nil {
		t.Error("the port for datagrams is open")
	}
	s.mu.Unlock()
	if l := s.Leader(); l == nil || l.Addr != "127.0.0.1" {
		t.Errorf("no way to the primary: %+v", l)
	}
	cancel()
	<-done
}
