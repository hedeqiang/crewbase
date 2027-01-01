package imconfig

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/im"
)

// Check is a credentials check before (or without) saving: it asks the
// platform who the bot is. Nothing is stored and no message is sent.
type Check struct {
	Platform string `json:"platform"`
	Region   string `json:"region"`
	AppID    string `json:"appId"`
	BotToken string `json:"botToken"`
	AppToken string `json:"appToken"`
	// ID of a saved gateway whose stored tokens fill in empty ones (edit).
	ID string `json:"id"`
}

// CheckResult says whether the platform accepted the credentials.
type CheckResult struct {
	OK    bool   `json:"ok"`
	Bot   string `json:"bot,omitempty"` // the bot's name there
	Error string `json:"error,omitempty"`
}

// fill completes a check with a saved gateway's settings and stored
// tokens (editing a gateway leaves its secrets blank). A saved gateway's
// tokens only go to its own platform.
func (s *Service) fill(in Check) Check {
	in.Platform, in.Region = legacy(in.Platform, in.Region)
	if in.ID == "" {
		return in
	}
	s.mu.Lock()
	g, ok := s.items[in.ID]
	s.mu.Unlock()
	if !ok || (in.Platform != "" && in.Platform != g.Platform) {
		return in
	}
	if in.Platform == "" {
		in.Platform = g.Platform
	}
	if in.Region == "" {
		in.Region = g.Region
	}
	if in.AppID == "" {
		in.AppID = g.AppID
	}
	if in.BotToken == "" {
		in.BotToken = s.resolve(botRef(g.ID))
	}
	if in.AppToken == "" {
		in.AppToken = s.resolve(appRef(g.ID))
	}
	return in
}

// Verify checks credentials against the platform via the provider's registered
// im.PlatformHelper. A rejected credential is a result (OK false), not an
// error; tokens never appear in it.
func (s *Service) Verify(ctx context.Context, in Check) (CheckResult, error) {
	in = s.fill(in)
	p, ok := platform(in.Platform)
	if !ok {
		return CheckResult{}, fmt.Errorf("unknown platform %q", in.Platform)
	}
	r, ok := p.region(in.Region)
	if !ok {
		return CheckResult{}, fmt.Errorf("unknown region %q", in.Region)
	}
	bot, app := strings.TrimSpace(in.BotToken), strings.TrimSpace(in.AppToken)
	switch {
	case bot == "":
		return CheckResult{}, errors.New("a bot token is required")
	case p.App && app == "":
		return CheckResult{}, errors.New("an app-level token is required")
	case p.AppID && strings.TrimSpace(in.AppID) == "":
		return CheckResult{}, errors.New("an app id is required")
	}
	helper, ok := im.LookupHelper(p.ID)
	if !ok {
		return CheckResult{}, fmt.Errorf("no check for %q", p.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	name, err := helper.Verify(ctx, im.PlatformCredentials{
		Domain:   r.Domain,
		AppID:    strings.TrimSpace(in.AppID),
		BotToken: bot,
		AppToken: app,
		Extra:    s.extra,
	})
	if err != nil {
		return CheckResult{Error: scrubSecrets(err.Error(), bot, app)}, nil
	}
	return CheckResult{OK: true, Bot: name}, nil
}

func scrubSecrets(msg string, secrets ...string) string {
	for _, tok := range secrets {
		if tok != "" {
			msg = strings.ReplaceAll(msg, tok, "***")
		}
	}
	return msg
}

func (s *Service) resolve(ref string) string {
	cs, err := s.creds()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, _ := cs.Resolve(ctx, ref)
	return v
}
