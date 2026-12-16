// Command egress is the webhook egress proxy (ADR-019 slice 6, threat model
// R3): a CONNECT-only proxy, in its own subnets with no task role, that the
// dispatcher tunnels every third-party connection through. It accepts IP
// literals only and re-checks each address and port; see internal/egress.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"

	"github.com/ticatwolves/notifex/internal/app"
	"github.com/ticatwolves/notifex/internal/egress"
	"github.com/ticatwolves/notifex/internal/lifecycle"
)

func main() { os.Exit(app.Main("egress", build)) }

func build(_ context.Context, rt *app.Runtime) ([]lifecycle.Component, error) {
	p := egress.New(egress.Options{
		MaxConns: rt.Config.EgressMaxConns, IdleTimeout: rt.Config.EgressIdleTimeout,
		Log: rt.Logger, Metrics: rt.Metrics,
	})
	return []lifecycle.Component{&server{p: p, addr: rt.Config.EgressListenAddr, log: rt.Logger}}, nil
}

type server struct {
	p    *egress.Proxy
	addr string
	log  *slog.Logger
}

func (s *server) Name() string { return "egress" }

func (s *server) Start(ctx context.Context) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("egress: listen %s: %w", s.addr, err)
	}
	s.log.Info("egress proxy listening", slog.String("addr", s.addr))
	err = s.p.Serve(ln)
	if errors.Is(err, egress.ErrClosed) {
		<-ctx.Done()
		return nil
	}
	return err
}

func (s *server) Stop(ctx context.Context) error { return s.p.Shutdown(ctx) }
