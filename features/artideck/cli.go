package artideck

// CLI invocation and ryugi.cli/v1 JSON envelope parsing.
//
// Artideck's CLI prints human progress lines on stdout before the final JSON
// record (schema: "ryugi.cli/v1"). We parse the last valid envelope line from
// stdout so progress chatter never breaks machine parsing.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// cliEnvelope is the standard ryugi.cli/v1 JSON response.
type cliEnvelope struct {
	Schema   string          `json:"schema"`
	Command  string          `json:"command"`
	Outcome  string          `json:"outcome"`
	Data     json.RawMessage `json:"data"`
	Warnings []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"warnings"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (e *cliEnvelope) errText() string {
	if e == nil || e.Error == nil {
		return ""
	}
	if e.Error.Code != "" {
		return e.Error.Code + ": " + e.Error.Message
	}
	return e.Error.Message
}

// runCLI executes `node <script> <args...> --format json` and parses the
// trailing ryugi.cli/v1 JSON envelope.
func (s *Service) runCLI(ctx context.Context, workdir string, args ...string) (*cliEnvelope, string, error) {
	// A cold hub can take longer to start than the CLI waits on its own
	// startup lock. Queue concurrent starts, respecting caller cancellation.
	if len(args) > 0 && args[0] == "start" {
		select {
		case s.startGate <- struct{}{}:
			defer func() { <-s.startGate }()
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	node := s.runtime.Node(ctx)
	if !node.OK {
		return nil, "", errors.New(node.Problem)
	}
	script := s.runtimeScript()
	if script == "" {
		return nil, "", errors.New("Artideck runtime is not installed (Settings › Plugins & skills › Apps › Artideck)")
	}
	fullArgs := append([]string{script}, args...)
	hasFormat := false
	for _, a := range args {
		if a == "--format" || a == "--json" || strings.HasPrefix(a, "--format=") {
			hasFormat = true
			break
		}
	}
	if !hasFormat {
		fullArgs = append(fullArgs, "--format", "json")
	}
	cmd := exec.CommandContext(ctx, node.Path, fullArgs...)
	if workdir != "" {
		cmd.Dir = workdir
	}
	env := os.Environ()
	if s.cfg.Home != "" {
		env = setEnv(env, "RYUGI_SERVER_HOME", s.cfg.Home)
	}
	if s.cfg.Ports != "" {
		env = setEnv(env, "RYUGI_ARTIFACTS_PORTS", s.cfg.Ports)
	}
	if s.cfg.BoardPorts != "" {
		env = setEnv(env, "RYUGI_ARTIFACTS_BOARD_PORTS", s.cfg.BoardPorts)
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	rawOut := strings.TrimSpace(stdout.String())
	envObj, ok := parseEnvelope(rawOut)
	if ok {
		// CLI may exit non-zero for semantic outcomes like issues (exit 3) or
		// human action (exit 2) while still returning a structured JSON envelope.
		if envObj.Outcome == "error" && envObj.Error != nil {
			return envObj, rawOut, errors.New(envObj.errText())
		}
		return envObj, rawOut, nil
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = rawOut
		}
		if msg == "" {
			msg = runErr.Error()
		}
		return nil, rawOut, fmt.Errorf("artideck: %s", msg)
	}
	return nil, rawOut, nil
}

// parseEnvelope scans stdout lines from last to first for a ryugi.cli/v1 JSON object.
func parseEnvelope(out string) (*cliEnvelope, bool) {
	if out == "" {
		return nil, false
	}
	// Try full output first (pretty-printed single JSON object).
	var full cliEnvelope
	if json.Unmarshal([]byte(out), &full) == nil && full.Schema == "ryugi.cli/v1" {
		return &full, true
	}
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var e cliEnvelope
		if json.Unmarshal([]byte(line), &e) == nil && e.Schema == "ryugi.cli/v1" {
			return &e, true
		}
	}
	return nil, false
}

func setEnv(env []string, key, val string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}
