package egress_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/egress"
	"github.com/ticatwolves/notifex/internal/netguard"
)

// loopbackOnly stands in for "public" so tests can reach local servers.
func loopbackOnly(a netip.Addr) bool { return a.Unmap().IsLoopback() }

// echoServer echoes bytes and counts accepted connections.
func echoServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	var n atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			n.Add(1)
			go func() { defer func() { _ = c.Close() }(); _, _ = io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String(), &n
}

func startProxy(t *testing.T, o egress.Options) (string, *egress.Proxy) {
	t.Helper()
	p := egress.New(o)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = p.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})
	return ln.Addr().String(), p
}

// connect sends raw bytes to the proxy and returns the status line's code
// and the open connection.
func connect(t *testing.T, proxy, raw string) (int, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", proxy)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = io.WriteString(c, raw)
	require.NoError(t, err)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return 0, c, br
	}
	_ = resp.Body.Close()
	return resp.StatusCode, c, br
}

func connectTo(target string) string {
	return fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
}

func TestTunnelRelaysBothWays(t *testing.T) {
	echo, accepted := echoServer(t)
	reg := prometheus.NewRegistry()
	proxy, _ := startProxy(t, egress.Options{Allow: loopbackOnly, Port: func(uint16) bool { return true }, Metrics: reg})

	code, c, br := connect(t, proxy, connectTo(echo))
	require.Equal(t, http.StatusOK, code)
	_, err := io.WriteString(c, "ping\n")
	require.NoError(t, err)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	assert.Equal(t, "ping\n", line)
	assert.EqualValues(t, 1, accepted.Load())

	n, err := testutil.GatherAndCount(reg, "notifex_egress_requests_total")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

func TestRefusesWithoutDialing(t *testing.T) {
	echo, accepted := echoServer(t)
	_, echoPort, _ := net.SplitHostPort(echo)
	loose := func(uint16) bool { return true }
	cases := []struct {
		name string
		o    egress.Options
		raw  string
		want int
	}{
		{"hostname, not an IP: no DNS in the proxy", egress.Options{Allow: loopbackOnly, Port: loose}, connectTo("localhost:" + echoPort), http.StatusBadRequest},
		{"loopback under the default rule", egress.Options{}, connectTo(echo), http.StatusForbidden},
		{"IPv4-mapped loopback", egress.Options{}, connectTo("[::ffff:127.0.0.1]:" + echoPort), http.StatusForbidden},
		{"IPv6 loopback", egress.Options{}, connectTo("[::1]:" + echoPort), http.StatusForbidden},
		{"private", egress.Options{}, connectTo("10.0.0.5:443"), http.StatusForbidden},
		{"metadata service", egress.Options{}, connectTo("169.254.169.254:80"), http.StatusForbidden},
		{"ECS task metadata", egress.Options{}, connectTo("169.254.170.2:1080"), http.StatusForbidden},
		{"CGNAT", egress.Options{}, connectTo("100.64.1.1:443"), http.StatusForbidden},
		{"NAT64", egress.Options{}, connectTo("[64:ff9b::a00:1]:443"), http.StatusForbidden},
		{"port outside the policy", egress.Options{Allow: loopbackOnly}, connectTo("127.0.0.1:22"), http.StatusForbidden},
		{"not CONNECT", egress.Options{Allow: loopbackOnly, Port: loose}, "GET http://" + echo + "/ HTTP/1.1\r\nHost: x\r\n\r\n", http.StatusMethodNotAllowed},
		{"bytes pipelined before the 200", egress.Options{Allow: loopbackOnly, Port: loose}, connectTo(echo) + "early", http.StatusBadRequest},
		{"oversized header", egress.Options{Allow: loopbackOnly, Port: loose}, "CONNECT " + echo + " HTTP/1.1\r\nX: " + strings.Repeat("a", 8<<10) + "\r\n\r\n", http.StatusBadRequest},
		{"garbage", egress.Options{Allow: loopbackOnly, Port: loose}, "\x16\x03\x01garbage\r\n\r\n", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxy, _ := startProxy(t, tc.o)
			code, _, _ := connect(t, proxy, tc.raw)
			assert.Equal(t, tc.want, code)
		})
	}
	assert.Zero(t, accepted.Load(), "a refused request must never reach the destination")
}

func TestDialerRechecksTheAddress(t *testing.T) {
	echo, accepted := echoServer(t)
	// The request check passes once; the dialer's own check must still
	// refuse. Proves the second layer inside the proxy is live.
	var calls atomic.Int32
	allow := func(a netip.Addr) bool { return calls.Add(1) == 1 && a.IsLoopback() }
	proxy, _ := startProxy(t, egress.Options{Allow: allow, Port: func(uint16) bool { return true }})
	code, _, _ := connect(t, proxy, connectTo(echo))
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Zero(t, accepted.Load())
}

func TestDialFailureIs502(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closed := ln.Addr().String()
	require.NoError(t, ln.Close())
	proxy, _ := startProxy(t, egress.Options{Allow: loopbackOnly, Port: func(uint16) bool { return true }, DialTimeout: time.Second})
	code, _, _ := connect(t, proxy, connectTo(closed))
	assert.Equal(t, http.StatusBadGateway, code)
}

func TestAllowedPort(t *testing.T) {
	for p, want := range map[uint16]bool{443: true, 25: true, 465: true, 587: true, 2525: true, 1024: true, 65535: true,
		80: false, 22: false, 0: false, 1023: false, 111: false} {
		assert.Equal(t, want, egress.AllowedPort(p), "port %d", p)
	}
}

func TestCapacityLimit(t *testing.T) {
	echo, _ := echoServer(t)
	proxy, _ := startProxy(t, egress.Options{Allow: loopbackOnly, Port: func(uint16) bool { return true }, MaxConns: 1})
	code, _, _ := connect(t, proxy, connectTo(echo))
	require.Equal(t, http.StatusOK, code)
	code, _, _ = connect(t, proxy, connectTo(echo))
	assert.Equal(t, http.StatusServiceUnavailable, code)
}

func TestSlowHeaderIsCut(t *testing.T) {
	proxy, _ := startProxy(t, egress.Options{Allow: loopbackOnly, HeaderTimeout: 200 * time.Millisecond})
	c, err := net.Dial("tcp", proxy)
	require.NoError(t, err)
	defer func() { _ = c.Close() }()
	_, _ = io.WriteString(c, "CONNECT 127.0.0.1:443 HTTP/1.1\r\n") // never finished
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	start := time.Now()
	_, _ = io.ReadAll(c)
	assert.Less(t, time.Since(start), 2*time.Second, "a half-sent request must not hold a slot")
}

func TestIdleTunnelIsCut(t *testing.T) {
	echo, _ := echoServer(t)
	proxy, _ := startProxy(t, egress.Options{Allow: loopbackOnly, Port: func(uint16) bool { return true }, IdleTimeout: 200 * time.Millisecond})
	code, c, br := connect(t, proxy, connectTo(echo))
	require.Equal(t, http.StatusOK, code)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	start := time.Now()
	_, err := br.ReadByte()
	assert.ErrorIs(t, err, io.EOF)
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestShutdownWaitsThenCuts(t *testing.T) {
	echo, _ := echoServer(t)
	p := egress.New(egress.Options{Allow: loopbackOnly, Port: func(uint16) bool { return true }})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- p.Serve(ln) }()
	code, _, _ := connect(t, ln.Addr().String(), connectTo(echo))
	require.Equal(t, http.StatusOK, code)

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = p.Shutdown(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded, "an open tunnel holds shutdown until the deadline")
	assert.GreaterOrEqual(t, time.Since(start), 250*time.Millisecond)
	assert.Less(t, time.Since(start), 2*time.Second, "at the deadline open tunnels are cut, not waited out")
	assert.ErrorIs(t, <-served, egress.ErrClosed)
	_, err = net.DialTimeout("tcp", ln.Addr().String(), 200*time.Millisecond)
	assert.Error(t, err, "no longer accepting")
}

// fixedResolver maps every name to the given addresses.
type fixedResolver []netip.Addr

func (r fixedResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r, nil
}

// End to end with netguard: TLS to a hostname through the proxy, with the
// certificate verified against the hostname, not the IP the proxy saw.
func TestNetguardThroughProxyVerifiesTLSHostname(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	proxy, _ := startProxy(t, egress.Options{Allow: loopbackOnly, Port: func(uint16) bool { return true }})

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	g := netguard.NewAllowing(loopbackOnly).WithProxy(proxy).WithResolver(fixedResolver{netip.MustParseAddr("127.0.0.1")})
	cl := g.HTTPClient(5*time.Second, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool})

	// httptest's certificate is for example.com.
	resp, err := cl.Get("https://example.com:" + port + "/")
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, "ok", string(body))

	_, err = cl.Get("https://not-the-cert.test:" + port + "/")
	var certErr *tls.CertificateVerificationError
	assert.ErrorAs(t, err, &certErr, "TLS is verified against the requested name")
}

// Both layers block on their own: the guard with an open proxy, and the
// proxy with an open guard.
func TestEachLayerBlocksAlone(t *testing.T) {
	echo, accepted := echoServer(t)
	_, port, _ := net.SplitHostPort(echo)
	open := func(netip.Addr) bool { return true }
	loopback := fixedResolver{netip.MustParseAddr("127.0.0.1")}

	strictProxy, _ := startProxy(t, egress.Options{})
	_, err := netguard.NewAllowing(open).WithProxy(strictProxy).WithResolver(loopback).
		DialContext(context.Background(), "tcp", "hook.test:"+port, time.Second)
	assert.ErrorIs(t, err, netguard.ErrBlocked, "the proxy refuses loopback even if the guard allowed it")

	openProxy, _ := startProxy(t, egress.Options{Allow: open, Port: func(uint16) bool { return true }})
	_, err = netguard.New().WithProxy(openProxy).WithResolver(loopback).
		DialContext(context.Background(), "tcp", "hook.test:"+port, time.Second)
	assert.ErrorIs(t, err, netguard.ErrBlocked, "the guard refuses loopback even if the proxy would allow it")

	assert.Zero(t, accepted.Load())
}
