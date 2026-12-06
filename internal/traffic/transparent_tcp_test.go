package traffic

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestTransparentTCPTerminatesTLSWithoutCONNECT(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "transparent-ok")
	}))
	defer upstream.Close()
	tp := newTestProxy(t, upstream)
	addr, err := tp.ListenTransparentTCP("127.0.0.1:0", func(netip.AddrPort) (string, error) {
		return upstream.Listener.Addr().String(), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	tlsConn := tls.Client(c, &tls.Config{RootCAs: tp.ca.Pool(), ServerName: "api.example.test"})
	if err := tlsConn.Handshake(); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(tlsConn, "GET /transparent HTTP/1.1\r\nHost: api.example.test\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(tlsConn), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	_ = tlsConn.Close()
	if string(body) != "transparent-ok" {
		t.Fatalf("body %q", body)
	}
	waitFor(t, "transparent flow", func() bool { return len(tp.store.Requests(Query{Device: "pixel"})) == 1 })
	r := tp.store.Requests(Query{Device: "pixel"})[0]
	if r.Method != "GET" || r.URL != "https://api.example.test/transparent" || !r.Decrypted || r.Status != 200 {
		t.Fatalf("flow %+v", r)
	}
}
