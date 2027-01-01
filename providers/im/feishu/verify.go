package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/hedeqiang/crewbase/features/im"
)

func init() {
	im.RegisterHelper("feishu", platformHelper{})
}

const maxListedChats = 500

var openIDPattern = regexp.MustCompile(`^ou_[a-zA-Z0-9_-]+$`)

type noopLogger struct{}

func (noopLogger) Debug(context.Context, ...any) {}
func (noopLogger) Info(context.Context, ...any)  {}
func (noopLogger) Warn(context.Context, ...any)  {}
func (noopLogger) Error(context.Context, ...any) {}

type platformHelper struct{}

var (
	_ im.PlatformHelper  = platformHelper{}
	_ im.DirectoryHelper = platformHelper{}
)

func newHelperClient(creds im.PlatformCredentials) *lark.Client {
	domain := strings.TrimRight(strings.TrimSpace(creds.Domain), "/")
	if domain == "" {
		domain = lark.FeishuBaseUrl
	}
	return lark.NewClient(creds.AppID, creds.BotToken,
		lark.WithOpenBaseUrl(domain),
		lark.WithHttpClient(&http.Client{Timeout: 10 * time.Second}),
		lark.WithEnableTokenCache(false),
		lark.WithLogger(noopLogger{}),
		lark.WithLogLevel(larkcore.LogLevelError),
	)
}

func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}

func tenantToken(ctx context.Context, cli *lark.Client, appID, appSecret string) (string, error) {
	resp, err := cli.GetTenantAccessTokenBySelfBuiltApp(ctx, &larkcore.SelfBuiltTenantAccessTokenReq{
		AppID:     appID,
		AppSecret: appSecret,
	})
	if err != nil {
		return "", unwrapURLError(err)
	}
	if resp == nil {
		return "", errors.New("rejected")
	}
	if !resp.Success() || resp.TenantAccessToken == "" {
		msg := strings.TrimSpace(resp.Msg)
		if msg == "" {
			msg = "rejected"
		}
		return "", fmt.Errorf("%d: %s", resp.Code, msg)
	}
	return resp.TenantAccessToken, nil
}

func botAppName(ctx context.Context, cli *lark.Client, token string) (string, error) {
	raw, err := cli.Get(ctx, "/open-apis/bot/v3/info", nil, larkcore.AccessTokenTypeTenant, larkcore.WithTenantAccessToken(token))
	if err != nil {
		return "", unwrapURLError(err)
	}
	if raw == nil {
		return "", errors.New("bot: empty response")
	}
	var b struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Bot  struct {
			AppName string `json:"app_name"`
		} `json:"bot"`
	}
	if err := json.Unmarshal(raw.RawBody, &b); err != nil {
		return "", fmt.Errorf("unexpected answer (HTTP %d)", raw.StatusCode)
	}
	if b.Code != 0 {
		msg := strings.TrimSpace(b.Msg)
		if msg == "" {
			msg = "not enabled"
		}
		return "", fmt.Errorf("bot: %d: %s", b.Code, msg)
	}
	return b.Bot.AppName, nil
}

// Verify checks the Feishu / Lark app credentials and returns the bot's name.
func (platformHelper) Verify(ctx context.Context, creds im.PlatformCredentials) (string, error) {
	cli := newHelperClient(creds)
	tok, err := tenantToken(ctx, cli, creds.AppID, creds.BotToken)
	if err != nil {
		return "", err
	}
	return botAppName(ctx, cli, tok)
}

// ListChats lists the groups the Feishu / Lark bot belongs to via oapi-sdk-go/v3.
func (platformHelper) ListChats(ctx context.Context, creds im.PlatformCredentials, includeBotName bool) (im.ChatListResult, error) {
	cli := newHelperClient(creds)
	tok, err := tenantToken(ctx, cli, creds.AppID, creds.BotToken)
	if err != nil {
		return im.ChatListResult{}, err
	}
	out := im.ChatListResult{Chats: []im.ChatInfo{}}
	if includeBotName {
		short, cancel := context.WithTimeout(ctx, 2*time.Second)
		out.Bot, _ = botAppName(short, cli, tok)
		cancel()
	}
	page := ""
	for len(out.Chats) < maxListedChats {
		b := larkim.NewListChatReqBuilder().PageSize(100)
		if page != "" {
			b.PageToken(page)
		}
		resp, err := cli.Im.Chat.List(ctx, b.Build(), larkcore.WithTenantAccessToken(tok))
		if err != nil {
			return im.ChatListResult{}, unwrapURLError(err)
		}
		if !resp.Success() {
			// 99991672: the app has not been granted the API's scope;
			// 99991676: the token lacks it.
			if resp.Code == 99991672 || resp.Code == 99991676 {
				return im.ChatListResult{Bot: out.Bot, Chats: []im.ChatInfo{}, Hint: im.HintNoPermission}, nil
			}
			return im.ChatListResult{}, fmt.Errorf("%d: groups could not be listed", resp.Code)
		}
		if resp.Data != nil {
			for _, it := range resp.Data.Items {
				if it == nil {
					continue
				}
				id := str(it.ChatId)
				status := str(it.ChatStatus)
				if id == "" || (status != "" && status != "normal") {
					continue // dissolved groups
				}
				ext := it.External != nil && *it.External
				out.Chats = append(out.Chats, im.ChatInfo{
					ID:          id,
					Name:        str(it.Name),
					Description: str(it.Description),
					External:    ext,
				})
			}
		}
		if resp.Data == nil || resp.Data.HasMore == nil || !*resp.Data.HasMore {
			break
		}
		nextPage := str(resp.Data.PageToken)
		if nextPage == "" || nextPage == page {
			break
		}
		page = nextPage
	}
	if len(out.Chats) == 0 {
		out.Hint = im.HintNotInGroups
	}
	return out, nil
}

// ListMembers lists one page of open_id members in chatID via oapi-sdk-go/v3.
func (platformHelper) ListMembers(ctx context.Context, creds im.PlatformCredentials, chatID, pageToken string) (im.MemberListResult, error) {
	cli := newHelperClient(creds)
	tok, err := tenantToken(ctx, cli, creds.AppID, creds.BotToken)
	if err != nil {
		return im.MemberListResult{}, err
	}
	b := larkim.NewGetChatMembersReqBuilder().
		ChatId(chatID).
		MemberIdType("open_id").
		PageSize(100)
	if pageToken != "" {
		b.PageToken(pageToken)
	}
	resp, err := cli.Im.ChatMembers.Get(ctx, b.Build(), larkcore.WithTenantAccessToken(tok))
	if err != nil {
		return im.MemberListResult{}, unwrapURLError(err)
	}
	out := im.MemberListResult{Members: []im.ChatMemberInfo{}}
	if resp.Code == 99991672 || resp.Code == 99991676 {
		out.Hint = im.HintNoPermission
		return out, nil
	}
	if !resp.Success() || (resp.ApiResp != nil && resp.ApiResp.StatusCode != http.StatusOK) {
		return im.MemberListResult{}, fmt.Errorf("%d: group members could not be listed", resp.Code)
	}
	if resp.Data == nil {
		return out, nil
	}
	seen := make(map[string]bool)
	for _, m := range resp.Data.Items {
		if m == nil {
			continue
		}
		id := str(m.MemberId)
		typ := str(m.MemberIdType)
		if (typ != "" && typ != "open_id") || !openIDPattern.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		out.Members = append(out.Members, im.ChatMemberInfo{
			ID:   id,
			Name: strings.TrimSpace(str(m.Name)),
		})
	}
	hasMore := resp.Data.HasMore != nil && *resp.Data.HasMore
	nextToken := str(resp.Data.PageToken)
	limited := resp.Data.TriggerSecurityConfLimit != nil && *resp.Data.TriggerSecurityConfLimit
	if hasMore && nextToken != "" && nextToken != pageToken {
		out.NextPageToken = nextToken
	} else if limited || hasMore {
		out.Hint = "limited"
	}
	return out, nil
}
