// Command crewd is the Crewbase daemon: the plugin host plus every builtin
// plugin, the local API gateway and (when built with the web UI) the
// desktop interface.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hedeqiang/crewbase/apps/internal/keychain"
	"github.com/hedeqiang/crewbase/apps/launch"
	"github.com/hedeqiang/crewbase/apps/web"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/sshwork"
	"github.com/hedeqiang/crewbase/internal/loginpath"
	"github.com/hedeqiang/crewbase/kernel"
)

type multi []string

func (m *multi) String() string     { return fmt.Sprint(*m) }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// fixPath gives the process the login shell's PATH (a seam for tests,
// which must not start a login shell).
var fixPath = func() { loginpath.Fix() }

// config is what the command line asks for.
type config struct {
	opts launch.Options
	dump bool
}

// usageError is a command line that does not parse (the flag package has
// already printed what is wrong and the usage).
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// parseFlags reads the command line (args without the program name).
func parseFlags(name string, args []string, stderr io.Writer) (config, error) {
	var cfg config
	var patches multi
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&cfg.dump, "dump-config", false, "print the resolved plugin tree and exit")
	fs.StringVar(&cfg.opts.Profile, "profile", "desktop", "profile: desktop | server | sdk")
	fs.StringVar(&cfg.opts.Root, "root", "", "data directory (default ~/.crewbase)")
	fs.StringVar(&cfg.opts.Addr, "addr", "", "gateway listen address (default 127.0.0.1:7788)")
	fs.Var(&patches, "patch", "extra patch file (repeatable)")
	if err := fs.Parse(args); err != nil {
		return config{}, usageError{err}
	}
	cfg.opts.Patches = patches
	return cfg, nil
}

// run is crewd with its command line (args[0] is the program name): it
// prints the resolved configuration with -dump-config, or serves until
// SIGINT / SIGTERM.
func run(args []string, stdout, stderr io.Writer) error {
	name := "crewd"
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	cfg, err := parseFlags(name, args, stderr)
	if err != nil {
		return err
	}
	// started by launchd, systemd or a GUI, PATH may lack where the agent
	// CLIs live; the login shell's PATH is added (a terminal's is kept)
	fixPath()

	if cfg.dump {
		entries, err := launch.Resolve(cfg.opts)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(stdout, kernel.DumpConfig(entries))
		return err
	}
	return serve(cfg.opts, stderr)
}

// serve starts every plugin and blocks until a signal, then unloads them.
func serve(o launch.Options, stderr io.Writer) error {
	if web.Available() {
		gateway.Static = web.Dist
	}
	o.SSHKeychain = keychain.Service(sshwork.KeychainService)
	h, err := launch.Start(o)
	if err != nil {
		return err
	}
	for _, p := range h.Plugins() {
		if p.State != kernel.StateActive {
			fmt.Fprintf(stderr, "plugin %s: %s %v %s\n", p.ID, p.State, p.Missing, p.Error)
		}
	}
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	// Close unloads every plugin in reverse order: subprocess trees are
	// killed, sessions flushed. Force exit on a second signal or after 15s.
	done := make(chan struct{})
	go func() {
		h.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-sig:
		fmt.Fprintln(stderr, "crewd: received second signal, forcing exit")
		os.Exit(1)
	case <-time.After(15 * time.Second):
		fmt.Fprintln(stderr, "crewd: shutdown timed out after 15s, forcing exit")
		os.Exit(1)
	}
	return nil
}

func main() {
	err := run(os.Args, os.Stdout, os.Stderr)
	var ue usageError
	switch {
	case err == nil:
	case errors.Is(err, flag.ErrHelp):
		os.Exit(0)
	case errors.As(err, &ue):
		os.Exit(2) // as flag.ExitOnError: the usage is already printed
	default:
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
