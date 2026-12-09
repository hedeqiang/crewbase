package lark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/internal/netproxy"
)

const (
	defaultExecTimeout = 60 * time.Second
	maxExecTimeout     = 5 * time.Minute
	maxOutputBytes     = 100 << 10
)

type execResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// buildEnv constructs the process environment for lark-cli: inherits host env
// (so macOS Keychain / ~/.lark-cli work), sets agent attribution, and forwards
// Crewbase's configured HTTP/SOCKS5 proxy if enabled.
func buildEnv() []string {
	env := os.Environ()
	env = append(env, "LARKSUITE_CLI_AGENT_NAME=crewbase")
	if p, ok := netproxy.Current(); ok {
		addr := p.URL().String()
		env = append(env,
			"LARKSUITE_CLI_PROXY_ENABLE=1",
			"LARKSUITE_CLI_PROXY_ADDRESS="+addr,
		)
		env = append(env, netproxy.Env()...)
	}
	return env
}

func (s *Service) execBin(ctx context.Context, bin string, args []string, cwd, stdin string) (execResult, error) {
	if bin == "" {
		return execResult{}, errors.New("lark-cli is not installed")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = buildEnv()
	if cwd != "" {
		cmd.Dir = cwd
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := execResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			return res, nil
		}
		return res, err
	}
	return res, nil
}

func (s *Service) run(ctx context.Context, args []string, cwd, stdin string) (execResult, error) {
	return s.execBin(ctx, s.resolveBinary(), args, cwd, stdin)
}

func clipOutput(s string) string {
	if len(s) <= maxOutputBytes {
		return s
	}
	return s[:maxOutputBytes] + fmt.Sprintf("\n...[output truncated, %d bytes total]", len(s))
}

// countSkills queries `lark-cli skills list` to report the embedded skill count.
func (s *Service) countSkills(ctx context.Context) (int, error) {
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.run(tctx, []string{"skills", "list"}, "", "")
	if err != nil {
		return 0, err
	}
	var env struct {
		OK     bool              `json:"ok"`
		Count  int               `json:"count"`
		Skills []json.RawMessage `json:"skills"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &env) == nil {
		n := env.Count
		if n == 0 {
			n = len(env.Skills)
		}
		s.mu.Lock()
		s.skillsCount = n
		s.skillsAt = time.Now()
		s.mu.Unlock()
		return n, nil
	}
	return 0, errors.New("unexpected skills list output")
}
