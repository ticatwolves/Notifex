package vendor_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/channel/vendor"
	"github.com/ticatwolves/notifex/internal/credential"
)

// TestEveryProviderHasASender: a provider tenants can configure but the
// dispatcher can't send through would fail every notification.
func TestEveryProviderHasASender(t *testing.T) {
	t.Parallel()
	live, mock := channel.NewRegistry(), channel.NewRegistry()
	vendor.RegisterLive(live, vendor.LiveConfig{AWS: aws.Config{Region: "ap-south-1"}, PlatformFrom: "n@mail.notifex.test", EHLOName: "notifex"})
	vendor.NewMock().RegisterAll(mock)
	for _, p := range credential.Catalog {
		_, err := live.Lookup(p.Channel, p.Name)
		assert.NoError(t, err, "live %s/%s", p.Channel, p.Name)
		_, err = mock.Lookup(p.Channel, p.Name)
		assert.NoError(t, err, "mock %s/%s", p.Channel, p.Name)
	}
}

// TestLiveSendersUseTheEgressProxy: with EGRESS_PROXY_ADDR set, every
// third-party send tunnels through the proxy and asks for the checked IP
// (ADR-019 slice 6). The fake proxy refuses, so nothing leaves the test.
func TestLiveSendersUseTheEgressProxy(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	seen := make(chan string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			req, err := http.ReadRequest(bufio.NewReader(c))
			if err == nil {
				seen <- req.Method + " " + req.RequestURI
			}
			_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
			_ = c.Close()
		}
	}()

	reg := channel.NewRegistry()
	vendor.RegisterLive(reg, vendor.LiveConfig{AWS: aws.Config{Region: "ap-south-1"}, EgressProxy: ln.Addr().String()})
	s, err := reg.Lookup("webhook", "signing")
	require.NoError(t, err)
	secret := "whsec_" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = s.Send(ctx, channel.Message{Webhook: json.RawMessage(`{"a":1}`)}, channel.Credential{
		Provider: "signing", Config: map[string]any{"url": "https://93.184.216.34/hook"}, Secret: map[string]any{"secret": secret},
	})
	require.Error(t, err, "the proxy refused, so the send fails")
	select {
	case got := <-seen:
		assert.Equal(t, "CONNECT 93.184.216.34:443", got)
	case <-time.After(3 * time.Second):
		t.Fatal("the webhook send never reached the egress proxy")
	}
}
