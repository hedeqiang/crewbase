package datasources

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Discovery is read-only and also works before a connection has been saved.
// The browser cannot provide a vault reference, TLS policy or arbitrary host.
type SLSDiscoveryRequest struct {
	ID            string `json:"id,omitempty"`
	Endpoint      string `json:"endpoint"`
	Project       string `json:"project,omitempty"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	SecurityToken string `json:"securityToken,omitempty"`
}

type SLSOptions = TargetOptions

var (
	slsRegion      = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9-]*\.)?([a-z0-9][a-z0-9-]*\.log\.aliyuncs\.com)$`)
	slsProjectName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)
)

func slsRegionHost(endpoint string) string {
	host := strings.TrimRight(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(endpoint)), "https://"), "/")
	if m := slsRegion.FindStringSubmatch(host); m != nil {
		return m[1]
	}
	return ""
}

func slsConfigRegion(cfg DataSourceConfig) string {
	if strings.TrimSpace(cfg.URL) != "" {
		return slsRegionHost(cfg.URL)
	}
	return slsRegionHost(cfg.Host)
}

func (s *Service) DiscoverSLS(ctx context.Context, req SLSDiscoveryRequest) SLSOptions {
	project := strings.TrimSpace(req.Project)
	cfg := DataSourceConfig{Driver: DriverAliyunSLS, URL: req.Endpoint, Database: project, Username: strings.TrimSpace(req.Username), Schema: req.SecurityToken}
	if req.ID != "" {
		s.mu.RLock()
		saved, ok := s.sources[req.ID]
		s.mu.RUnlock()
		if !ok || saved.Driver != DriverAliyunSLS {
			return SLSOptions{Issue: "credentials"}
		}
		// The query console only needs a saved source ID. Keep the connection
		// and its temporary token on the server, separate from edit-form drafts.
		if req.Endpoint == "" {
			cfg.URL, cfg.Host, cfg.Schema = saved.URL, saved.Host, saved.Schema
		}
		if cfg.Username == "" {
			cfg.Username = saved.Username
		}
		cfg.PasswordRef = saved.PasswordRef
		cfg.AllowTables, cfg.DenyTables = saved.AllowTables, saved.DenyTables
	}
	host := slsConfigRegion(cfg)
	if host == "" || (project != "" && !slsProjectName.MatchString(project)) {
		return SLSOptions{Issue: "endpoint"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn := s.resolveConn(ctx, cfg, req.Password)
	if cfg.Username == "" || conn.Password == "" {
		return SLSOptions{Issue: "credentials"}
	}
	return slsListNames(ctx, conn, "https://"+host)
}

// Avoid hiding invalid credentials behind the manual-selection fallback.
func slsListIssue(err error) string {
	var api *slsAPIError
	if !errors.As(err, &api) || (api.status != http.StatusForbidden && api.status != http.StatusUnauthorized) {
		return "failed"
	}
	switch api.code {
	case "SignatureNotMatch", "InvalidAccessKeyId", "AccessKeyIdNotExist", "InvalidSecurityToken", "SecurityTokenExpired":
		return "credentials"
	case "AccessDenied", "ProjectUnauthorized", "LogStoreUnauthorized":
		return "denied"
	}
	if api.status == http.StatusUnauthorized {
		return "credentials"
	}
	return "denied"
}

// ListProject is region-scoped. ListLogStores is project-scoped. Neither
// enumerates indexes or reads log data. Do not echo provider error bodies.
func slsListNames(ctx context.Context, conn ResolvedConn, base string) SLSOptions {
	client, err := newSLSClientAt(ctx, conn, base)
	if err != nil {
		return SLSOptions{Issue: "credentials"}
	}
	defer client.close()
	out := SLSOptions{Names: []string{}}
	const size = 500
	offset := 0
	for page := 0; ; page++ {
		if page == 20 {
			out.Issue = "partial"
			break
		}
		var count, total int
		if client.project == "" {
			projects, n, err := client.listProjects(offset, size)
			if err != nil {
				return SLSOptions{Issue: slsListIssue(err)}
			}
			count, total = len(projects), n
			for _, p := range projects {
				if slsProjectName.MatchString(p.Name) {
					out.Names = append(out.Names, p.Name)
				}
			}
		} else {
			stores, n, err := client.listStores(offset, size)
			if err != nil {
				return SLSOptions{Issue: slsListIssue(err)}
			}
			count, total = len(stores), n
			for _, ls := range stores {
				if ls != "" && CheckTableAccess(ls, conn.Config.AllowTables, conn.Config.DenyTables) == nil {
					out.Names = append(out.Names, ls)
				}
			}
		}
		offset += count
		if count == 0 || offset >= total {
			break
		}
	}
	slices.Sort(out.Names)
	out.Names = slices.Compact(out.Names)
	return out
}
