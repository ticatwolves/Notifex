package egress_test

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ticatwolves/notifex/internal/egress"
)

// FuzzRequest feeds arbitrary bytes as the CONNECT request. The proxy must
// answer or close within the header timeout, never panic, and never dial
// an address its rule refused (the rule here refuses everything and counts
// how often it was asked).
func FuzzRequest(f *testing.F) {
	for _, s := range []string{
		"CONNECT 1.2.3.4:443 HTTP/1.1\r\n\r\n",
		"CONNECT example.com:443 HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"CONNECT [::1]:443 HTTP/1.1\r\n\r\n",
		"CONNECT 1.2.3.4:443 HTTP/1.0\r\n\r\nGET / HTTP/1.1\r\n\r\n",
		"CONNECT 1.2.3.4%eth0:443 HTTP/1.1\r\n\r\n",
		"CONNECT 0x7f.1:443 HTTP/1.1\r\n\r\n",
		"CONNECT 017700000001:443 HTTP/1.1\r\n\r\n",
		"GET / HTTP/1.1\r\n\r\n",
		"\x00\xff",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		var asked atomic.Int32
		p := egress.New(egress.Options{
			Allow:         func(netip.Addr) bool { asked.Add(1); return false },
			HeaderTimeout: 100 * time.Millisecond,
		})
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Skip(err)
		}
		go func() { _ = p.Serve(ln) }()
		defer func() { _ = p.Shutdown(t.Context()) }()

		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		_, _ = c.Write(in)
		if _, err := io.ReadAll(c); err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				t.Fatalf("proxy held the connection past the header timeout")
			}
		}
		if asked.Load() > 1 {
			t.Fatalf("rule asked %d times for one request", asked.Load())
		}
	})
}
