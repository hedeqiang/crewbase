package discord

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/hedeqiang/crewbase/features/im"
)

func init() {
	im.RegisterHelper("discord", platformHelper{})
}

type platformHelper struct{}

var _ im.PlatformHelper = platformHelper{}

// Verify checks the Discord bot token via discordgo (GET /users/@me).
func (platformHelper) Verify(ctx context.Context, creds im.PlatformCredentials) (string, error) {
	s, err := discordgo.New("Bot " + creds.BotToken)
	if err != nil {
		return "", err
	}
	s.Client = &http.Client{Timeout: 10 * time.Second}
	s.MaxRestRetries = 0
	s.LogLevel = -1
	if base, ok := creds.Extra["discordAPI"].(string); ok && strings.TrimSpace(base) != "" {
		s.Client.Transport = rewriteBaseTransport{base: strings.TrimRight(strings.TrimSpace(base), "/")}
	}
	u, err := s.User("@me", discordgo.WithContext(ctx))
	if err != nil {
		var re *discordgo.RESTError
		if errors.As(err, &re) {
			msg := "rejected"
			if re.Message != nil && strings.TrimSpace(re.Message.Message) != "" {
				msg = re.Message.Message
			}
			if re.Response != nil {
				return "", fmt.Errorf("HTTP %d: %s", re.Response.StatusCode, msg)
			}
			return "", errors.New(msg)
		}
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			return "", ue.Err
		}
		return "", err
	}
	return u.Username, nil
}

// rewriteBaseTransport redirects discordgo's default API host to a test server.
type rewriteBaseTransport struct {
	base string
}

func (t rewriteBaseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u, err := url.Parse(t.base)
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.URL.Scheme = u.Scheme
	clone.URL.Host = u.Host
	clone.Host = u.Host
	return http.DefaultTransport.RoundTrip(clone)
}
