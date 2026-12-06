package server

import (
	"context"
	"net"
	"net/http"
	"net/netip"
)

type peerKey struct{}

// ConnContext stores the TCP peer address of every connection in the request
// context. Set it as http.Server.ConnContext; PeerAddr reads it back. Unlike
// r.RemoteAddr no middleware can rewrite it, and no request header reaches it.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, peerKey{}, c.RemoteAddr().String())
}

// PeerAddr returns the socket peer ("ip:port") recorded by ConnContext, or ""
// when the request did not come through a server that set it.
func PeerAddr(r *http.Request) string {
	s, _ := r.Context().Value(peerKey{}).(string)
	return s
}

// isLoopbackPeer reports whether the socket peer is 127.0.0.0/8 or ::1
// (also as ::ffff:127.x). A missing or unparsable peer is not loopback.
func isLoopbackPeer(r *http.Request) bool {
	ap, err := netip.ParseAddrPort(PeerAddr(r))
	if err != nil {
		return false
	}
	return ap.Addr().Unmap().IsLoopback()
}

// LoopbackWrites answers 403 to every request whose method is not GET, HEAD
// or OPTIONS unless its TCP peer is a loopback address. Only the socket peer
// counts: X-Forwarded-For, X-Real-IP and True-Client-IP are ignored. A proxy
// on the same host that forwards to 127.0.0.1 / ::1 would make outside
// traffic look local; proxies must reach blocksrv on a non-loopback address.
func LoopbackWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !isLoopbackPeer(r) {
				RenderErr(w, http.StatusForbidden, "writes are accepted from localhost only")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
