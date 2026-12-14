package datasources

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
)

var (
	errURIInvalid = errors.New("invalid connection URI")
	errURIScheme  = errors.New("unsupported connection URI scheme")
	errURIHost    = errors.New("connection URI requires a host")
	errURIPort    = errors.New("port must be between 1 and 65535")
	errURITLS     = errors.New("unsupported or conflicting TLS settings")
)

// ParseConnectionURI returns only fields that the connection form can display
// and edit. Never propagate net/url errors: their messages include credentials.
func ParseConnectionURI(raw string) (map[string]any, error) {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || s == "" || strings.Contains(s, "#") || u.Opaque != "" {
		return nil, errURIInvalid
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errURIInvalid
	}

	var driver DriverKind
	var port int
	switch u.Scheme {
	case "mysql", "mariadb":
		driver, port = DriverMySQL, 3306
	case "postgres", "postgresql":
		driver, port = DriverPostgres, 5432
	case "clickhouse":
		driver, port = DriverClickHouse, 8123
	case "sqlite", "sqlite3", "file":
		path := u.Host + u.Path
		if strings.TrimSpace(path) == "" || u.User != nil {
			return nil, errURIInvalid
		}
		return map[string]any{"driver": DriverSQLite, "url": path}, nil
	case "http", "https":
		if u.Port() == "8123" || u.Port() == "8443" {
			driver = DriverClickHouse
		} else {
			driver = DriverElasticsearch
		}
	default:
		return nil, errURIScheme
	}

	host := u.Hostname()
	if host == "" {
		return nil, errURIHost
	}
	if strings.HasSuffix(u.Host, ":") {
		return nil, errURIPort
	}
	if p := u.Port(); p != "" {
		port, err = strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return nil, errURIPort
		}
	}

	out := map[string]any{"driver": driver}
	if u.User != nil {
		out["username"] = u.User.Username()
		if pw, ok := u.User.Password(); ok {
			out["password"] = pw
		}
		u.User = nil
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		if u.Scheme == "https" {
			out["tlsMode"] = "require"
		}
		// Query strings are not valid base endpoints. Do not store an API
		// token from the query in the plain-text URL field.
		if driver == DriverElasticsearch {
			if len(q) != 0 {
				return nil, errURIInvalid
			}
			u.ForceQuery = false
			out["url"] = u.String()
			if _, ok := out["username"]; ok {
				out["authType"] = "basic"
			}
			return out, nil
		}
		// ClickHouse sends requests to the URL in preference to host:port.
		// Keep one editable source of truth instead of a hidden URL override.
		if (u.Path != "" && u.Path != "/") || len(q) > 1 || (len(q) == 1 && len(q["database"]) != 1) {
			return nil, errURIInvalid
		}
		if db := q.Get("database"); db != "" {
			out["database"] = db
		}
	} else {
		if db := strings.TrimPrefix(u.Path, "/"); db != "" {
			out["database"] = db
		}
		if sp := q.Get("search_path"); driver == DriverPostgres && sp != "" {
			out["schema"] = sp
		}
		tls, err := connectionTLS(driver, q)
		if err != nil {
			return nil, err
		}
		if tls != "" {
			out["tlsMode"] = tls
		}
	}
	out["host"], out["port"] = host, port
	return out, nil
}

func connectionTLS(driver DriverKind, q url.Values) (string, error) {
	modes := append(q["sslmode"], q["tls"]...)
	if len(modes) == 0 {
		return "", nil
	}
	if len(modes) > 1 {
		return "", errURITLS
	}
	mode := strings.ToLower(modes[0])
	switch mode {
	case "true", "require":
		return "require", nil
	case "false", "disable":
		return "disable", nil
	case "skip-verify":
		return mode, nil
	case "prefer", "preferred":
		if driver != DriverClickHouse {
			return "prefer", nil
		}
	case "verify-ca", "verify-full":
		if driver == DriverPostgres {
			return mode, nil
		}
	}
	return "", errURITLS
}
