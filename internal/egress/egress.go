// Package egress is the webhook egress proxy (ADR-019 slice 6, threat model
// R3): a CONNECT-only forward proxy that the dispatcher's netguard dialer
// goes through for every third-party destination. It is a second layer
// behind netguard, not a replacement:
//
//   - The client (netguard) resolves the host, checks every address and asks
//     for the checked IP. The proxy accepts only an IP literal, so it does no
//     DNS and a rebinding answer can't reach it.
//   - The proxy checks the address again (public unicast only) and the port
//     (AllowedPort), and the dialer re-checks the address it actually
//     connects to.
//   - It runs in its own subnets with no task role, so the metadata endpoint
//     gives it nothing.
//
// Only the bytes after the CONNECT handshake are relayed; they are TLS for
// every destination except an SMTP server before STARTTLS, and are never
// read or logged.
package egress

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ticatwolves/notifex/internal/netguard"
)

// AllowedPort is the union of the ports Notifex sends to: 443 and
// 1024-65535 (webhooks, vendor APIs, APNs) and the SMTP ports 25, 465 and
// 587 (2525 is in the high range). Each channel checks its own narrower
// rule before dialing.
func AllowedPort(p uint16) bool {
	return p == 443 || p == 25 || p == 465 || p == 587 || p >= 1024
}

// Options configure a Proxy. Zero values take the defaults.
type Options struct {
	Allow       func(netip.Addr) bool // default netguard.PublicAddr
	Port        func(uint16) bool     // default AllowedPort
	DialTimeout time.Duration         // default 10 s
	IdleTimeout time.Duration         // default 60 s with no bytes either way
	// HeaderTimeout bounds reading the CONNECT request (default 10 s).
	HeaderTimeout time.Duration
	MaxConns      int // default 1024; beyond it, 503
	Log           *slog.Logger
	Metrics       prometheus.Registerer
}

// Proxy is the CONNECT proxy. Serve it on a listener; Shutdown stops it.
type Proxy struct {
	o     Options
	sem   chan struct{}
	conns prometheus.Gauge
	reqs  *prometheus.CounterVec
	bytes *prometheus.CounterVec

	mu      sync.Mutex
	ln      net.Listener
	active  map[net.Conn]struct{}
	closing bool
	wg      sync.WaitGroup
}

// Result labels for notifex_egress_requests_total.
const (
	resultOK        = "ok"
	resultBlocked   = "blocked"
	resultBadReq    = "bad_request"
	resultDialFail  = "dial_failed"
	resultOverLimit = "over_capacity"
)

const maxHeaderSize = 4 << 10

// New returns a proxy. Its metrics are registered on o.Metrics, if set.
func New(o Options) *Proxy {
	if o.Allow == nil {
		o.Allow = netguard.PublicAddr
	}
	if o.Port == nil {
		o.Port = AllowedPort
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = 10 * time.Second
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = 60 * time.Second
	}
	if o.HeaderTimeout <= 0 {
		o.HeaderTimeout = 10 * time.Second
	}
	if o.MaxConns <= 0 {
		o.MaxConns = 1024
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	p := &Proxy{
		o:      o,
		sem:    make(chan struct{}, o.MaxConns),
		active: map[net.Conn]struct{}{},
		conns: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "notifex_egress_connections", Help: "Tunnels open through the egress proxy.",
		}),
		reqs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_egress_requests_total", Help: "CONNECT requests by result.",
		}, []string{"result"}),
		bytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_egress_bytes_total", Help: "Bytes relayed, by direction.",
		}, []string{"direction"}),
	}
	if o.Metrics != nil {
		o.Metrics.MustRegister(p.conns, p.reqs, p.bytes)
	}
	return p
}

// ErrClosed is returned by Serve after Shutdown.
var ErrClosed = errors.New("egress: proxy closed")

// Serve accepts connections on ln until Shutdown or a listener error.
func (p *Proxy) Serve(ln net.Listener) error {
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return ErrClosed
	}
	p.ln = ln
	p.mu.Unlock()
	for {
		c, err := ln.Accept()
		if err != nil {
			p.mu.Lock()
			closing := p.closing
			p.mu.Unlock()
			if closing {
				return ErrClosed
			}
			return fmt.Errorf("egress: accept: %w", err)
		}
		if !p.track(c) {
			_ = c.Close()
			return ErrClosed
		}
		go p.handle(c)
	}
}

func (p *Proxy) track(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing {
		return false
	}
	p.active[c] = struct{}{}
	p.wg.Add(1)
	return true
}

func (p *Proxy) untrack(c net.Conn) {
	p.mu.Lock()
	delete(p.active, c)
	p.mu.Unlock()
	p.wg.Done()
}

// Shutdown stops accepting, lets open tunnels finish until ctx is done,
// then closes the rest.
func (p *Proxy) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	p.closing = true
	if p.ln != nil {
		_ = p.ln.Close()
	}
	p.mu.Unlock()
	done := make(chan struct{})
	go func() { p.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		p.mu.Lock()
		for c := range p.active {
			_ = c.Close()
		}
		p.mu.Unlock()
		<-done
		return fmt.Errorf("egress: tunnels cut at shutdown: %w", ctx.Err())
	}
}

func (p *Proxy) handle(c net.Conn) {
	defer p.untrack(c)
	defer func() { _ = c.Close() }()

	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	default:
		p.reqs.WithLabelValues(resultOverLimit).Inc()
		reply(c, http.StatusServiceUnavailable)
		return
	}

	_ = c.SetReadDeadline(time.Now().Add(p.o.HeaderTimeout))
	br := bufio.NewReaderSize(io.LimitReader(c, maxHeaderSize), maxHeaderSize)
	req, err := http.ReadRequest(br)
	if err != nil {
		p.reqs.WithLabelValues(resultBadReq).Inc()
		reply(c, http.StatusBadRequest)
		return
	}
	if req.Method != http.MethodConnect {
		p.reqs.WithLabelValues(resultBadReq).Inc()
		reply(c, http.StatusMethodNotAllowed)
		return
	}
	// A CONNECT must be followed by nothing until the 200: a client that
	// pipelines bytes ahead of the reply is not netguard.
	if br.Buffered() > 0 {
		p.reqs.WithLabelValues(resultBadReq).Inc()
		reply(c, http.StatusBadRequest)
		return
	}
	target, err := netip.ParseAddrPort(req.RequestURI)
	if err != nil {
		// Hostnames are refused: resolving here would reopen DNS rebinding.
		p.reqs.WithLabelValues(resultBadReq).Inc()
		reply(c, http.StatusBadRequest)
		return
	}
	if !p.o.Allow(target.Addr()) || !p.o.Port(target.Port()) {
		p.reqs.WithLabelValues(resultBlocked).Inc()
		p.o.Log.Warn("egress: destination blocked", slog.String("addr", target.Addr().String()), slog.Int("port", int(target.Port())))
		reply(c, http.StatusForbidden)
		return
	}

	d := net.Dialer{Timeout: p.o.DialTimeout, Control: p.control}
	up, err := d.DialContext(context.Background(), "tcp", target.String())
	if err != nil {
		p.reqs.WithLabelValues(resultDialFail).Inc()
		reply(c, http.StatusBadGateway)
		return
	}
	defer func() { _ = up.Close() }()
	_ = c.SetReadDeadline(time.Time{})
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	p.reqs.WithLabelValues(resultOK).Inc()
	p.conns.Inc()
	defer p.conns.Dec()
	p.relay(c, up)
}

// control re-checks the address the dialer connects to.
func (p *Proxy) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !p.o.Allow(ap.Addr()) || !p.o.Port(ap.Port()) {
		return netguard.ErrBlocked
	}
	return nil
}

// relay copies both ways until either side closes or nothing moves for
// IdleTimeout.
func (p *Proxy) relay(client, up net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	cp := func(dst, src net.Conn, dir string) {
		defer wg.Done()
		n, _ := io.Copy(dst, &idleReader{c: src, other: dst, idle: p.o.IdleTimeout})
		p.bytes.WithLabelValues(dir).Add(float64(n))
		// Half-close so the other direction can finish, then unblock it.
		if tc, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		} else {
			_ = dst.Close()
		}
	}
	go cp(up, client, "out")
	go cp(client, up, "in")
	wg.Wait()
}

// idleReader pushes both connections' deadlines forward on every read, so
// a tunnel is cut only when neither side has sent anything for idle.
type idleReader struct {
	c, other net.Conn
	idle     time.Duration
}

func (r *idleReader) Read(b []byte) (int, error) {
	t := time.Now().Add(r.idle)
	_ = r.c.SetReadDeadline(t)
	_ = r.other.SetReadDeadline(t)
	n, err := r.c.Read(b)
	if err != nil {
		return n, fmt.Errorf("egress: relay: %w", err)
	}
	return n, nil
}

func reply(c net.Conn, status int) {
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", status, http.StatusText(status))
}
