package channel

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hedeqiang/crewbase/core/session"
)

// The composer uses the same small grammar. Both implementations run the
// cases in testdata/routing.json. Never use a client preview as authority.
var (
	fenceStart   = regexp.MustCompile("^(?:`{3,}|~{3,})")
	inlineToken  = regexp.MustCompile("`+" + `|"[^"]*"|“[^”]*”|「[^」]*」|『[^』]*』|(?:^|[\s\p{Z}\p{Han}([（【，,。;；:：!！?？、])@([\p{L}\p{N}_-]+)`)
	domainSuffix = regexp.MustCompile(`^(?:/|\.[\p{L}\p{N}_-])`)
)

func mentionHandles(text string) []string {
	var handles []string
	var fence string
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, ">") {
			continue
		}
		if fence = fenceStart.FindString(line); fence != "" {
			continue
		}
		ticks := 0
		for _, span := range inlineToken.FindAllStringSubmatchIndex(line, -1) {
			if line[span[0]] == '`' {
				width := span[1] - span[0]
				if ticks == 0 {
					ticks = width
				} else if ticks == width {
					ticks = 0
				}
			} else if ticks == 0 && span[2] >= 0 && !domainSuffix.MatchString(line[span[3]:]) {
				handles = append(handles, line[span[2]:span[3]])
			}
		}
	}
	return handles
}

// IDs take precedence so autocomplete can always disambiguate a name.
// An empty entry means several members have that display name.
func (s *Service) memberHandles(ss *session.Session) map[string]string {
	ids := ss.Meta().Agents
	handles := make(map[string]string, 2*len(ids))
	for _, id := range ids {
		if a, ok := s.agents.Get(id); ok {
			key := strings.ToLower(a.Spec().Name)
			if _, exists := handles[key]; exists {
				handles[key] = ""
			} else {
				handles[key] = id
			}
		}
	}
	for _, id := range ids {
		handles[strings.ToLower(id)] = id
	}
	return handles
}

// mentioned are the members text @mentions, in order (none: nil).
func (s *Service) mentioned(ss *session.Session, text string) ([]string, error) {
	var out []string
	if strings.Contains(text, "@") {
		members := s.memberHandles(ss)
		seen := make(map[string]bool)
		for _, handle := range mentionHandles(text) {
			id, ok := members[strings.ToLower(handle)]
			if !ok || seen[id] {
				continue
			}
			if id == "" {
				return nil, fmt.Errorf("ambiguous @%s: select a member by ID", handle)
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}
