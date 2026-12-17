// Package netguard is the SSRF guard for outbound connections to
// tenant-chosen destinations (webhook URLs, SMTP hosts, vendor APIs):
// every connection is checked against the resolved IP address at connect
// time, so DNS rebinding can't reach private space (threat model B4).
package netguard

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"syscall"
	"time"
)

// ErrBlocked means the destination resolved to an address that isn't
// public unicast.
var ErrBlocked = errors.New("netguard: destination address not allowed")

// blockedPrefixes are ranges beyond what netip's predicates cover.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 can reach IPv4 private space
}

// PublicAddr reports whether ip is a public unicast address.
func PublicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Guard builds guarded dialers and HTTP clients.
type Guard struct {
	allow func(netip.Addr) bool
	// proxy, when set, is the egress proxy (host:port) every connection is
	// tunnelled through (ADR-019 slice 6).
	proxy    string
	resolver Resolver
}

// Resolver looks up a host's addresses (net.DefaultResolver by default).
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// WithResolver returns a copy of g that resolves names with r in proxy
// mode (tests). Direct mode always uses the system resolver.
func (g *Guard) WithResolver(r Resolver) *Guard {
	c := *g
	c.resolver = r
	return &c
}

// New returns a guard that allows public unicast addresses only.
func New() *Guard { return &Guard{allow: PublicAddr} }

// NewAllowing returns a guard with a custom address rule (tests that serve
// from loopback). Never use it in production wiring.
func NewAllowing(allow func(netip.Addr) bool) *Guard { return &Guard{allow: allow} }

// WithProxy returns a copy of g that tunnels every connection through the
// egress proxy at addr (host:port; a name with several addresses fails
// over between them). The guard still resolves the destination and checks
// every address itself, then asks the proxy for the checked IP, so the
// address can't change between the check and the connect and the proxy
// never resolves names. An empty addr returns g unchanged.
func (g *Guard) WithProxy(addr string) *Guard {
	if addr == "" {
		return g
	}
	c := *g
	c.proxy = addr
	return &c
}

// Proxied reports whether g tunnels through an egress proxy.
func (g *Guard) Proxied() bool { return g.proxy != "" }

// control runs after DNS resolution, once per address tried.
func (g *Guard) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !g.allow(ap.Addr()) {
		return ErrBlocked
	}
	return nil
}

// Dialer returns a net.Dialer that refuses non-allowed addresses.
func (g *Guard) Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: g.control}
}

// DialContext dials through the guard (and the egress proxy, if set).
func (g *Guard) DialContext(ctx context.Context, network, addr string, timeout time.Duration) (net.Conn, error) {
	if g.proxy != "" {
		return g.dialProxy(ctx, network, addr, timeout)
	}
	c, err := g.Dialer(timeout).DialContext(ctx, network, addr)
	if err != nil {
		return nil, fmt.Errorf("netguard: dial: %w", err)
	}
	return c, nil
}

// ErrProxy means the egress proxy refused or failed the tunnel for a
// reason other than the destination being blocked.
var ErrProxy = errors.New("netguard: egress proxy failed")

// dialProxy resolves addr, keeps the allowed addresses and asks the proxy
// for each in turn until one tunnel opens.
func (g *Guard) dialProxy(ctx context.Context, network, addr string, timeout time.Duration) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("netguard: %s: only tcp goes through the egress proxy", network)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("netguard: dial: %w", err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("netguard: dial: bad port %q", portStr)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		var r Resolver = net.DefaultResolver
		if g.resolver != nil {
			r = g.resolver
		}
		if ips, err = r.LookupNetIP(ctx, "ip", host); err != nil {
			return nil, fmt.Errorf("netguard: resolve: %w", err)
		}
	}
	lastErr := ErrBlocked
	for _, ip := range ips {
		if !g.allow(ip) {
			continue
		}
		c, err := g.connect(ctx, netip.AddrPortFrom(ip.Unmap(), uint16(port)))
		if err == nil {
			return c, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

// connect opens one tunnel to target through the proxy.
func (g *Guard) connect(ctx context.Context, target netip.AddrPort) (net.Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", g.proxy)
	if err != nil {
		return nil, fmt.Errorf("%w: dial proxy: %w", ErrProxy, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	t := target.String()
	if _, err := fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", t, t); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("%w: %w", ErrProxy, err)
	}
	br := bufio.NewReaderSize(c, 1024)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("%w: %w", ErrProxy, err)
	}
	_ = resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusForbidden:
		_ = c.Close()
		return nil, ErrBlocked
	case resp.StatusCode != http.StatusOK:
		_ = c.Close()
		return nil, fmt.Errorf("%w: %s", ErrProxy, resp.Status)
	case br.Buffered() > 0:
		// The proxy speaks only after the 200; bytes here would be the
		// destination's, read ahead of TLS. Refuse rather than lose them.
		_ = c.Close()
		return nil, fmt.Errorf("%w: data before the tunnel opened", ErrProxy)
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}

// HTTPClient returns a client that dials through the guard, ignores proxy
// environment variables, never follows redirects (a redirect is returned
// as the response) and requires TLS 1.2+. tlsConf may be nil.
func (g *Guard) HTTPClient(timeout time.Duration, tlsConf *tls.Config) *http.Client {
	if tlsConf == nil {
		tlsConf = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return g.DialContext(ctx, network, addr, 10*time.Second)
			},
			TLSClientConfig:       tlsConf,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: timeout,
			MaxIdleConns:          200,
			MaxIdleConnsPerHost:   20,
			IdleConnTimeout:       90 * time.Second,
			ForceAttemptHTTP2:     true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Drain reads and discards up to n bytes of r, so the connection can be
// reused without reading an unbounded body.
func Drain(r io.Reader, n int64) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r, n))
}
