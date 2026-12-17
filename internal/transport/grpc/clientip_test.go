package grpctransport_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	notifexv1 "github.com/ticatwolves/notifex/api/gen/notifex/v1"
	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/clientip"
	"github.com/ticatwolves/notifex/internal/ratelimit"
	grpctransport "github.com/ticatwolves/notifex/internal/transport/grpc"
)

type rejectAll struct{}

func (rejectAll) Authenticate(context.Context, string) (auth.Principal, error) {
	return auth.Principal{}, auth.ErrUnauthenticated
}

// TestClientIPMetadata: behind the load balancer every gRPC peer is the
// load balancer; with trust on, failed-auth limits key on the address
// CloudFront sets (ADR-019 slice 6).
func TestClientIPMetadata(t *testing.T) {
	t.Parallel()
	client := func(t *testing.T, trust bool) func(ip string) codes.Code {
		srv := grpctransport.NewDataServer(slog.New(slog.DiscardHandler), grpctransport.Deps{
			APIKeys: rejectAll{}, Trigger: ratelimit.New(1000, 1000, 100), AuthFail: ratelimit.New(1, 1, 100),
			TrustClientIPHeader: trust,
		}, false)
		comp := grpctransport.NewComponent(srv, "127.0.0.1:0")
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		require.NoError(t, comp.Listen(ctx))
		go func() { _ = comp.Start(ctx) }()
		t.Cleanup(func() { _ = comp.Stop(context.Background()) })
		conn, err := grpc.NewClient(comp.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		c := notifexv1.NewNotifexServiceClient(conn)
		return func(ip string) codes.Code {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			md := metadata.Pairs("authorization", "Bearer nope")
			if ip != "" {
				md.Append(clientip.MetadataKey, ip)
			}
			_, err := c.Trigger(metadata.NewOutgoingContext(ctx, md), &notifexv1.TriggerRequest{Workflow: "w"})
			return status.Code(err)
		}
	}

	trusted := client(t, true)
	assert.Equal(t, codes.Unauthenticated, trusted("203.0.113.1"))
	assert.Equal(t, codes.Unauthenticated, trusted("203.0.113.2"), "each viewer has its own budget")
	assert.Equal(t, codes.ResourceExhausted, trusted("203.0.113.1"))
	assert.Equal(t, codes.Unauthenticated, trusted("203.0.113.3:443"), "junk falls back to the peer")
	assert.Equal(t, codes.ResourceExhausted, trusted(""), "the peer's own budget is now spent")

	untrusted := client(t, false)
	assert.Equal(t, codes.Unauthenticated, untrusted("203.0.113.1"))
	assert.Equal(t, codes.ResourceExhausted, untrusted("203.0.113.2"), "without trust the metadata is ignored")
}
