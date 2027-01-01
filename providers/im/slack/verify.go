package slack

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/slack-go/slack"

	"github.com/hedeqiang/crewbase/features/im"
)

func init() {
	im.RegisterHelper("slack", platformHelper{})
}

type platformHelper struct{}

var _ im.PlatformHelper = platformHelper{}

func (platformHelper) Verify(ctx context.Context, creds im.PlatformCredentials) (string, error) {
	opts := []slack.Option{
		slack.OptionAppLevelToken(creds.AppToken),
		slack.OptionHTTPClient(&http.Client{Timeout: 10 * time.Second}),
	}
	if v, ok := creds.Extra["apiURL"].(string); ok && strings.TrimSpace(v) != "" {
		opts = append(opts, slack.OptionAPIURL(strings.TrimRight(strings.TrimSpace(v), "/")+"/"))
	}
	api := slack.New(creds.BotToken, opts...)
	auth, err := api.AuthTestContext(ctx)
	if err != nil {
		return "", fmt.Errorf("bot token: %w", cleanErr(err))
	}
	// The app-level token opens Socket Mode; asking for a URL is harmless.
	if _, _, err := api.StartSocketModeContext(ctx); err != nil {
		return "", fmt.Errorf("app-level token: %w", cleanErr(err))
	}
	if auth.Team != "" {
		return auth.User + " · " + auth.Team, nil
	}
	return auth.User, nil
}

func cleanErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}
