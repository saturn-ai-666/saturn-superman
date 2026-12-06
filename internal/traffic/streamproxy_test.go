package traffic

import (
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestStreamProxyTCPRecordsBoundedFlow(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		c, err := echo.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	store := NewStreamStore(10, 1<<20)
	events := NewEventHub()
	eventCh, cancel := events.Subscribe(32)
	defer cancel()
	p := &StreamProxy{Store: store, Events: events}
	addr, err := p.ListenTCP("127.0.0.1:0", echo.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Fatalf("echo %q", got)
	}
	_ = c.Close()
	waitForStream(t, func() bool {
		flows := store.Flows("")
		return len(flows) == 1 && !flows[0].End.IsZero()
	})
	flows := store.Flows("")
	if flows[0].Network != "tcp" || flows[0].Sent == 0 || flows[0].Received == 0 || len(flows[0].Chunks) < 2 {
		t.Fatalf("flow %+v", flows[0])
	}
	seenStream := false
	for {
		select {
		case event := <-eventCh:
			if event.Kind == EventTCPMessage && event.Stream != nil && event.Stream.ID == flows[0].ID {
				seenStream = true
			}
		default:
			if !seenStream {
				t.Fatal("TCP message event did not include its stream")
			}
			return
		}
	}
}

func TestStreamProxyUDPRecordsDatagrams(t *testing.T) {
	echo, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		b := make([]byte, 1024)
		for i := 0; i < 2; i++ {
			n, addr, err := echo.ReadFromUDP(b)
			if err != nil {
				return
			}
			_, _ = echo.WriteToUDP(b[:n], addr)
		}
	}()
	store := NewStreamStore(10, 1<<20)
	p := &StreamProxy{Store: store, UDPIdleTimeout: 50 * time.Millisecond}
	addr, err := p.ListenUDP("127.0.0.1:0", echo.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	c, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 16)
	n, err := c.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(b[:n]) != "ping" {
		t.Fatalf("echo %q", b[:n])
	}
	if _, err := c.Write([]byte("pong")); err != nil {
		t.Fatal(err)
	}
	n, err = c.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(b[:n]) != "pong" {
		t.Fatalf("second echo %q", b[:n])
	}
	waitForStream(t, func() bool {
		flows := store.Flows("")
		return len(flows) == 1 && !flows[0].End.IsZero()
	})
	if got := store.Flows("")[0].Network; got != "udp" {
		t.Fatalf("network %q", got)
	}
}

func TestTransparentResolverRequired(t *testing.T) {
	if err := ValidateTransparentResolver(&StreamProxy{}); err == nil {
		t.Fatal("expected missing resolver error")
	}
	if err := ValidateTransparentResolver(&StreamProxy{Resolve: func(string, string, netip.AddrPort) (string, error) { return "", nil }}); err != nil {
		t.Fatal(err)
	}
}

func waitForStream(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("stream flow did not finish")
}
