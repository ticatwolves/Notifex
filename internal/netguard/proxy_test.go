package netguard_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/netguard"
)

type resolver []netip.Addr

func (r resolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) { return r, nil }

// fakeProxy records each CONNECT target and answers with reply(target).
type fakeProxy struct {
	mu      sync.Mutex
	targets []string
	addr    string
}

func newFakeProxy(t *testing.T, reply func(target string) string) *fakeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	p := &fakeProxy{addr: ln.Addr().String()}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				req, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				p.mu.Lock()
				p.targets = append(p.targets, req.Method+" "+req.RequestURI)
				p.mu.Unlock()
				_, _ = io.WriteString(c, reply(req.RequestURI))
				time.Sleep(50 * time.Millisecond)
			}()
		}
	}()
	return p
}

func (p *fakeProxy) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...)
}

const ok200 = "HTTP/1.1 200 Connection Established\r\n\r\n"

func dial(g *netguard.Guard, addr string) error {
	c, err := g.DialContext(context.Background(), "tcp", addr, 2*time.Second)
	if c != nil {
		_ = c.Close()
	}
	return err
}

func TestProxyModeAsksForTheCheckedIP(t *testing.T) {
	p := newFakeProxy(t, func(string) string { return ok200 })
	g := netguard.New().WithProxy(p.addr).WithResolver(resolver{
		netip.MustParseAddr("10.0.0.7"),        // private: skipped, never sent
		netip.MustParseAddr("169.254.169.254"), // metadata: skipped
		netip.MustParseAddr("93.184.216.34"),
	})
	require.NoError(t, dial(g, "hooks.example.com:443"))
	assert.Equal(t, []string{"CONNECT 93.184.216.34:443"}, p.seen(), "only the checked IP, never the name")
}

func TestProxyModeBlocksBeforeContactingTheProxy(t *testing.T) {
	p := newFakeProxy(t, func(string) string { return ok200 })
	for _, addrs := range [][]netip.Addr{
		{netip.MustParseAddr("127.0.0.1")},
		{netip.MustParseAddr("10.1.2.3"), netip.MustParseAddr("::1")},
		{netip.MustParseAddr("::ffff:192.168.0.1")},
	} {
		err := dial(netguard.New().WithProxy(p.addr).WithResolver(resolver(addrs)), "rebind.example:443")
		assert.ErrorIs(t, err, netguard.ErrBlocked)
	}
	assert.ErrorIs(t, dial(netguard.New().WithProxy(p.addr), "127.0.0.1:443"), netguard.ErrBlocked, "IP literals too")
	assert.Empty(t, p.seen())
}

func TestProxyModeFailsOverAndMapsErrors(t *testing.T) {
	a, b := netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("93.184.216.35")

	p := newFakeProxy(t, func(target string) string {
		if target == a.String()+":443" {
			return "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n"
		}
		return ok200
	})
	require.NoError(t, dial(netguard.New().WithProxy(p.addr).WithResolver(resolver{a, b}), "x.example:443"))
	assert.Equal(t, []string{"CONNECT 93.184.216.34:443", "CONNECT 93.184.216.35:443"}, p.seen())

	forbidden := newFakeProxy(t, func(string) string { return "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n" })
	assert.ErrorIs(t, dial(netguard.New().WithProxy(forbidden.addr).WithResolver(resolver{a}), "x.example:443"), netguard.ErrBlocked)

	down := newFakeProxy(t, func(string) string { return "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n" })
	assert.ErrorIs(t, dial(netguard.New().WithProxy(down.addr).WithResolver(resolver{a}), "x.example:443"), netguard.ErrProxy)

	early := newFakeProxy(t, func(string) string { return ok200 + "unexpected" })
	assert.ErrorIs(t, dial(netguard.New().WithProxy(early.addr).WithResolver(resolver{a}), "x.example:443"), netguard.ErrProxy,
		"bytes ahead of the tunnel are refused, not dropped")

	assert.ErrorIs(t, dial(netguard.New().WithProxy("127.0.0.1:1").WithResolver(resolver{a}), "x.example:443"), netguard.ErrProxy)
}

func TestProxyModeIsTCPOnly(t *testing.T) {
	_, err := netguard.New().WithProxy("127.0.0.1:1").DialContext(context.Background(), "udp", "1.1.1.1:53", time.Second)
	require.Error(t, err)
	assert.True(t, netguard.New().WithProxy("p:3128").Proxied())
	assert.False(t, netguard.New().WithProxy("").Proxied())
}
