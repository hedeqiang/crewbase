package credentials

import (
	"fmt"
	"regexp"
	"strings"
)

// UserSecretPrefix is the vault reference prefix for user-managed secrets.
const UserSecretPrefix = "vault:crewbase/"

var (
	validSecretNameRe = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)
	invalidSecretChar = regexp.MustCompile(`[^A-Za-z0-9._@-]+`)
	reservedNames     = map[string]bool{
		"anthropic": true,
		"openai":    true,
		"gemini":    true,
		"deepseek":  true,
	}
	reservedPrefixes = []string{
		"provider-",
		"mcp-",
		"im-",
		"agentdocs-",
	}
	reservedSuffixes = []string{
		"-bot",
		"-app",
	}
)

// ValidSecretName reports whether name is a valid vault secret identifier.
func ValidSecretName(name string) bool {
	return validSecretNameRe.MatchString(name)
}

// IsReservedSecretName reports whether name belongs to Crewbase's internal
// credentials (model providers, MCP servers, IM bots, built-in apps) rather
// than a user-managed secret.
func IsReservedSecretName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return true
	}
	if reservedNames[low] {
		return true
	}
	for _, p := range reservedPrefixes {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	for _, s := range reservedSuffixes {
		if strings.HasSuffix(low, s) {
			return true
		}
	}
	return false
}

// NormalizeSecretName turns an arbitrary label or env var hint (e.g.
// "STRIPE_API_KEY" or "My GitHub Token") into a valid, non-reserved vault
// secret name.
func NormalizeSecretName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, UserSecretPrefix)
	s = strings.TrimPrefix(s, "crewbase/")
	s = invalidSecretChar.ReplaceAllString(s, "_")
	s = strings.Trim(s, "._-")
	if len(s) > 56 {
		s = strings.TrimRight(s[:56], "._-")
	}
	if s == "" {
		s = "secret"
	}
	if IsReservedSecretName(s) {
		// Disambiguate away from reserved prefixes/suffixes/exact names.
		for _, p := range reservedPrefixes {
			if strings.HasPrefix(s, p) {
				s = "user_" + s
				break
			}
		}
		if IsReservedSecretName(s) {
			s += "_secret"
		}
		if len(s) > 64 {
			s = s[:64]
		}
	}
	return s
}

// UserSecretRef validates name and returns its vault reference
// ("vault:crewbase/<name>").
func UserSecretRef(name string) (string, error) {
	if !ValidSecretName(name) {
		return "", fmt.Errorf("secret name %q must be 1-64 characters of letters, digits, and . _ @ -", name)
	}
	if IsReservedSecretName(name) {
		return "", fmt.Errorf("secret name %q is reserved for Crewbase internal credentials", name)
	}
	return UserSecretPrefix + name, nil
}

// IsUserSecretRef reports whether ref is a valid user-managed vault secret
// reference ("vault:crewbase/<name>") that agent tools are allowed to resolve.
// Internal credentials (provider keys, MCP tokens, IM bots, app tokens) and
// non-vault schemes (env:, mem:) are rejected.
func IsUserSecretRef(ref string) bool {
	if !strings.HasPrefix(ref, UserSecretPrefix) {
		return false
	}
	name := strings.TrimPrefix(ref, UserSecretPrefix)
	return ValidSecretName(name) && !IsReservedSecretName(name)
}
