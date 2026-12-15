// Package semantic binds the shared memory and library settings to the vector engine.
package semantic

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/internal/vecindex"
	"github.com/hedeqiang/crewbase/kernel"
)

const File = "semantic.json"

type Config struct {
	Enabled   bool    `json:"enabled"`
	Model     string  `json:"model"` // "" = auto, "local" = hash-256, or "provider/model"
	Alpha     float64 `json:"alpha"` // 0 = lexical, 1 = semantic
	AutoIndex bool    `json:"autoIndex"`
	Endpoint  string  `json:"endpoint,omitempty"`
	APIKeyRef string  `json:"apiKeyRef,omitempty"` // vault: or env: reference
}

func Default() Config {
	return Config{Enabled: true, Alpha: 0.5, AutoIndex: true}
}

func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Default(), err
	}
	cfg := Default()
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Default(), err
	}
	cfg, err = cfg.Normalize()
	if err != nil {
		return Default(), err
	}
	return cfg, nil
}

func (cfg Config) Normalize() (Config, error) {
	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.APIKeyRef = strings.TrimSpace(cfg.APIKeyRef)
	cfg.Alpha = min(1, max(0, cfg.Alpha))
	if cfg.Endpoint != "" && !validEndpoint(cfg.Endpoint) {
		return Config{}, errors.New("endpoint must be an HTTPS base URL (HTTP is only allowed on localhost)")
	}
	return cfg, nil
}

func validEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	local := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	return u.Scheme == "https" || u.Scheme == "http" && local
}

func (cfg Config) ResolverConfig(c *kernel.Context) vecindex.ResolverConfig {
	rc := vecindex.ResolverConfig{ModelRef: cfg.Model, Endpoint: cfg.Endpoint}
	if ref := cfg.APIKeyRef; ref != "" {
		rc.KeyFunc = func(ctx context.Context) (string, error) {
			if name, ok := strings.CutPrefix(ref, "env:"); ok {
				return os.Getenv(name), nil
			}
			if c != nil {
				if cs, ok := kernel.Lookup[*credentials.Service](c, credentials.ServiceKey); ok {
					return cs.Resolve(ctx, ref)
				}
			}
			return "", errors.New("credentials service unavailable")
		}
	}
	return rc
}

func NewResolver(c *kernel.Context, cfg vecindex.ResolverConfig) *vecindex.Resolver {
	var registry *llm.Registry
	if c != nil {
		registry, _ = kernel.Lookup[*llm.Registry](c, llm.ServiceKey)
	}
	return vecindex.NewResolver(registry, cfg)
}
