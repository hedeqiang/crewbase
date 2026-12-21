package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/core/tools"
)

const (
	revisionPrefix    = "Local skill revision: "
	instructionTokens = 4096
)

// Revision reads the host-generated marker in an invocation or a successful
// skill_load result. Never accept markers embedded in the actual body.
func Revision(text string) string {
	first, rest, _ := strings.Cut(text, "\n")
	if strings.HasPrefix(first, "# Skill: ") {
		first, _, _ = strings.Cut(rest, "\n")
	}
	digest, ok := strings.CutPrefix(first, revisionPrefix)
	if !ok || len(digest) != sha256.Size*2 {
		return ""
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return ""
	}
	return digest
}

// ResolveActive only recovers an unchanged local skill visible to this
// agent. A similarly named skill in a different workspace is not a match.
func (s *Service) ResolveActive(agentID, name, digest string) (string, bool) {
	if digest == "" {
		return "", false
	}
	sk, body, files, err := s.Load(agentID, name)
	if err != nil {
		return "", false
	}
	text, err := instructionPage(sk, body, files, 1)
	if err != nil || Revision(text) != digest {
		return "", false
	}
	return text, true
}

func instructionPage(sk Skill, body string, files []string, page int) (string, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode(sk)
	_ = enc.Encode(files)
	_, _ = h.Write([]byte(body))
	revision := hex.EncodeToString(h.Sum(nil))
	text := instructions(sk, body, files)
	part, more, err := tools.TextPage(text, page, instructionTokens)
	if err != nil {
		return "", err
	}
	out := revisionPrefix + revision + "\n"
	if page > 1 {
		out += fmt.Sprintf("Page %d\n", page)
	}
	out += part
	if more {
		out += fmt.Sprintf("\n[Incomplete. Before acting, continue with skill_load name=%q page=%d revision=%q.]", sk.Name, page+1, revision)
	}
	return out, nil
}
