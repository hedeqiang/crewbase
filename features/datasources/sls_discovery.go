package datasources

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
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
	if project != "" {
		host = project + "." + host
	}
	return slsListNames(ctx, conn, "https://"+host, host)
}

// Avoid hiding invalid credentials behind the manual-selection fallback.
func slsListIssue(status int, body []byte) string {
	if status != http.StatusForbidden && status != http.StatusUnauthorized {
		return "failed"
	}
	var detail struct {
		Code string `json:"errorCode"`
	}
	_ = json.Unmarshal(body, &detail)
	switch detail.Code {
	case "SignatureNotMatch", "InvalidAccessKeyId", "AccessKeyIdNotExist", "InvalidSecurityToken", "SecurityTokenExpired":
		return "credentials"
	case "AccessDenied", "ProjectUnauthorized", "LogStoreUnauthorized":
		return "denied"
	}
	if status == http.StatusUnauthorized {
		return "credentials"
	}
	return "denied"
}

// ListProject is region-scoped. ListLogStores is project-scoped. Neither
// enumerates indexes or reads log data. Do not echo provider error bodies.
func slsListNames(ctx context.Context, conn ResolvedConn, base, host string) SLSOptions {
	path := "/"
	if conn.Config.Database != "" {
		path = "/logstores"
	}
	out := SLSOptions{Names: []string{}}
	const size = 500
	offset := 0
	for page := 0; ; page++ {
		if page == 20 {
			out.Issue = "partial"
			break
		}
		params := map[string]string{"offset": strconv.Itoa(offset), "size": strconv.Itoa(size)}
		body, _, status, err := slsDoAt(ctx, conn, base, host, http.MethodGet, path, params, nil)
		if err != nil || status != http.StatusOK {
			return SLSOptions{Issue: slsListIssue(status, body)}
		}
		var data struct {
			Total    int `json:"total"`
			Projects []struct {
				Name string `json:"projectName"`
			} `json:"projects"`
			Logstores []string `json:"logstores"`
		}
		if json.Unmarshal(body, &data) != nil {
			return SLSOptions{Issue: "failed"}
		}
		count := len(data.Logstores)
		if path == "/" {
			count = len(data.Projects)
			for _, p := range data.Projects {
				if slsProjectName.MatchString(p.Name) {
					out.Names = append(out.Names, p.Name)
				}
			}
		} else {
			for _, ls := range data.Logstores {
				if ls != "" && CheckTableAccess(ls, conn.Config.AllowTables, conn.Config.DenyTables) == nil {
					out.Names = append(out.Names, ls)
				}
			}
		}
		offset += count
		if count == 0 || offset >= data.Total {
			break
		}
	}
	slices.Sort(out.Names)
	out.Names = slices.Compact(out.Names)
	return out
}
