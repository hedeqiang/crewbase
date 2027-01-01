// Command crew-relay is the Crewbase relay server: hosts (crewd) and their
// paired devices both connect out to it, so no host opens an inbound port.
// It forwards end-to-end encrypted frames and never sees tokens or
// content — except public webhooks a host opted into (/v1/hooks/…), which
// their senders cannot encrypt; --no-hooks turns that intake off. With the web UI built in, it also serves the app devices open
// from a pairing link.
//
//	crew-relay --addr :8443 --tls-cert cert.pem --tls-key key.pem
//	crew-relay --addr 127.0.0.1:8080          # behind a TLS-terminating proxy
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hedeqiang/crewbase/apps/web"
	"github.com/hedeqiang/crewbase/features/relay"
)

const (
	defaultMaxHeaderBytes = 64 << 10
	shutdownTimeout       = 5 * time.Second
)

type config struct {
	addr     string
	tlsCert  string
	tlsKey   string
	origins  []string
	maxHosts int
	noWeb    bool
	noHooks  bool
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("crew-relay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		cfg        config
		originsRaw string
	)
	fs.StringVar(&cfg.addr, "addr", "127.0.0.1:8080", "listen address")
	fs.StringVar(&cfg.tlsCert, "tls-cert", "", "TLS certificate (PEM); omit behind a TLS proxy")
	fs.StringVar(&cfg.tlsKey, "tls-key", "", "TLS key (PEM)")
	fs.StringVar(&originsRaw, "origins", "", "extra allowed web origins for device connections, comma-separated hosts")
	fs.IntVar(&cfg.maxHosts, "max-hosts", 1000, "hosts online at once")
	fs.BoolVar(&cfg.noWeb, "no-web", false, "do not serve the web app")
	fs.BoolVar(&cfg.noHooks, "no-hooks", false, "do not accept public webhooks for hosts (/v1/hooks/…); they pass through the relay unencrypted")
	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	for _, part := range strings.Split(originsRaw, ",") {
		if o := strings.TrimSpace(part); o != "" {
			cfg.origins = append(cfg.origins, o)
		}
	}
	return cfg, nil
}

func newRelayServer(cfg config, log *slog.Logger) (*relay.Server, *http.Server) {
	if log == nil {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	rcfg := relay.ServerConfig{
		MaxHosts: cfg.maxHosts,
		Origins:  cfg.origins,
		Log:      log,
		NoHooks:  cfg.noHooks,
	}
	if web.Available() && !cfg.noWeb {
		rcfg.Web = web.Dist
	}
	rs := relay.NewServer(rcfg)
	srv := &http.Server{
		Addr:              cfg.addr,
		Handler:           rs.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    defaultMaxHeaderBytes,
	}
	return rs, srv
}

func run(ctx context.Context, cfg config, log *slog.Logger, onListen func(addr string)) error {
	if log == nil {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	rs, srv := newRelayServer(cfg, log)
	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return err
	}
	if onListen != nil {
		onListen(ln.Addr().String())
	}
	log.Info("relay listening", "addr", ln.Addr().String(), "tls", cfg.tlsCert != "", "web", web.Available() && !cfg.noWeb)

	errCh := make(chan error, 1)
	go func() {
		var serveErr error
		if cfg.tlsCert != "" {
			serveErr = srv.ServeTLS(ln, cfg.tlsCert, cfg.tlsKey)
		} else {
			serveErr = srv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		_ = rs.Close()
		return err
	case <-ctx.Done():
		// Actively close hijacked Host/Client WebSocket connections before HTTP shutdown.
		_ = rs.Close()
		sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			_ = srv.Close()
		}
		return <-errCh
	}
}

func main() {
	cfg, err := parseFlags(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, log, nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
