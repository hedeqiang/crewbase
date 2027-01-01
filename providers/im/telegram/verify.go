package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/im"
)

func init() {
	im.RegisterHelper("telegram", platformHelper{})
}

type platformHelper struct{}

var _ im.PlatformHelper = platformHelper{}

// Verify checks a Telegram bot token by calling getMe against the Bot API.
func (platformHelper) Verify(ctx context.Context, creds im.PlatformCredentials) (string, error) {
	base := "https://api.telegram.org"
	if v, ok := creds.Extra["apiBase"].(string); ok && strings.TrimSpace(v) != "" {
		base = v
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/bot"+creds.BotToken+"/getMe", nil)
	if err != nil {
		return "", errors.New("bad request")
	}
	cl := &http.Client{Timeout: 10 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			return "", ue.Err // drop the URL (it carries the token)
		}
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var r apiResp
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", fmt.Errorf("unexpected answer (HTTP %d)", resp.StatusCode)
	}
	if !r.OK {
		msg := strings.TrimSpace(r.Description)
		if msg == "" {
			msg = "rejected"
		}
		return "", errors.New(msg)
	}
	var me tgUser
	if err := json.Unmarshal(r.Result, &me); err != nil {
		return "", fmt.Errorf("unexpected answer (HTTP %d)", resp.StatusCode)
	}
	if me.Username != "" {
		return "@" + me.Username, nil
	}
	return me.FirstName, nil
}
