package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/knadh/koanf/v2"

	"github.com/algonode/blocksrv/conf"
)

type fakeConn struct {
	net.Conn
	remote net.Addr
}

func (c fakeConn) RemoteAddr() net.Addr { return c.remote }

// fullRouter is the production middleware chain with a PUT and a GET route.
func fullRouter(t *testing.T) http.Handler {
	t.Helper()
	k := koanf.New(".")
	if err := conf.Defaults(k); err != nil {
		t.Fatal(err)
	}
	s, err := New(k)
	if err != nil {
		t.Fatal(err)
	}
	ok := func(w http.ResponseWriter, r *http.Request) { RenderEmptyOK(w) }
	s.Router().Put("/n2/conduit/genesis", ok)
	s.Router().Post("/v2/ledger/sync", ok)
	s.Router().Get("/v2/status", ok)
	return s.Router()
}

// serveFrom runs one request through h as if it arrived on a TCP connection from peer.
func serveFrom(h http.Handler, peer, method string, hdr map[string]string) int {
	req := httptest.NewRequest(method, "/n2/conduit/genesis", strings.NewReader("x"))
	if method == http.MethodPost {
		req = httptest.NewRequest(method, "/v2/ledger/sync", nil)
	}
	if method == http.MethodGet {
		req = httptest.NewRequest(method, "/v2/status", nil)
	}
	req.RemoteAddr = "127.0.0.1:1" // must not matter: only the socket peer counts
	if peer != "" {
		addr, _ := net.ResolveTCPAddr("tcp", peer)
		req = req.WithContext(ConnContext(context.Background(), fakeConn{remote: addr}))
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestLoopbackWrites(t *testing.T) {
	h := fullRouter(t)
	forged := map[string]string{
		"X-Forwarded-For": "127.0.0.1",
		"X-Real-IP":       "127.0.0.1",
		"True-Client-IP":  "127.0.0.1",
		"Forwarded":       "for=127.0.0.1",
	}
	cases := []struct {
		name, peer, method string
		hdr                map[string]string
		want               int
	}{
		{"outside PUT", "203.0.113.5:4444", http.MethodPut, nil, http.StatusForbidden},
		{"outside PUT with forged headers", "203.0.113.5:4444", http.MethodPut, forged, http.StatusForbidden},
		{"outside v6 PUT with forged headers", "[2001:db8::1]:4444", http.MethodPut, forged, http.StatusForbidden},
		{"outside POST", "203.0.113.5:4444", http.MethodPost, forged, http.StatusForbidden},
		{"host public IP (local proxy) PUT", "95.217.118.168:4444", http.MethodPut, nil, http.StatusForbidden},
		{"no recorded peer", "", http.MethodPut, nil, http.StatusForbidden},
		{"outside GET", "203.0.113.5:4444", http.MethodGet, nil, http.StatusOK},
		{"loopback v4 PUT", "127.0.0.1:5555", http.MethodPut, nil, http.StatusOK},
		{"loopback 127/8 PUT", "127.0.0.53:5555", http.MethodPut, nil, http.StatusOK},
		{"loopback v6 PUT", "[::1]:5555", http.MethodPut, nil, http.StatusOK},
		{"loopback v4-mapped PUT", "[::ffff:127.0.0.1]:5555", http.MethodPut, nil, http.StatusOK},
		{"loopback POST", "127.0.0.1:5555", http.MethodPost, nil, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := serveFrom(h, tc.peer, tc.method, tc.hdr); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

// Over a real loopback socket the ConnContext wiring lets writes through.
func TestLoopbackWritesOverTCP(t *testing.T) {
	ts := httptest.NewUnstartedServer(fullRouter(t))
	ts.Config.ConnContext = ConnContext
	ts.Start()
	defer ts.Close()
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/n2/conduit/genesis", strings.NewReader("x"))
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback PUT over TCP: %d", resp.StatusCode)
	}
}
