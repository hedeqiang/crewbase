package imconfig

// Picking the group in the connect dialog instead of pasting its id: for
// 飞书 / Lark the groups the bot is in are listed (GET /open-apis/im/v1/
// chats with the app's tenant token; it needs one of the im:chat
// permissions, e.g. im:chat:readonly). Nothing is stored and nothing is
// sent to the groups.
//
//	POST /api/im/config/chats  {platform, region, appId, botToken, id}
//	  → {bot?, chats: [{id, name, description, external}], hint?}

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Chat is a group the bot can post to.
type Chat struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	External    bool   `json:"external,omitempty"`
}

// ChatList is what the dialog shows. Hint names what to do when the list
// cannot be read (a missing permission) or is empty; the dialog still
// accepts a pasted id then.
type ChatList struct {
	Bot   string `json:"bot,omitempty"`
	Chats []Chat `json:"chats"`
	Hint  string `json:"hint,omitempty"`
}

// Hints the UI words (it translates them).
const (
	HintNoPermission = "permission" // group or member directory scope missing
	HintNotInGroups  = "empty"      // the bot is in no group yet
	HintNoList       = "unsupported"
)

// maxChats bounds the listing (pages of 100).
const maxChats = 500

// Both directories use the bot's own app. Open IDs from a personal
// Lark login or another application cannot identify this bot's senders.
func (s *Service) directory(ctx context.Context, in Check) (base, token string, err error) {
	if in.ID != "" && in.BotToken == "" {
		saved := s.fill(Check{ID: in.ID})
		in.Platform, in.Region = legacy(in.Platform, in.Region)
		if (in.Platform != "" && in.Platform != saved.Platform) || (in.Region != "" && in.Region != saved.Region) || (in.AppID != "" && in.AppID != saved.AppID) {
			return "", "", errors.New("the App Secret is required for a different app or region")
		}
		in = saved
	} else {
		in = s.fill(in)
	}
	p, ok := platform(in.Platform)
	if !ok {
		return "", "", fmt.Errorf("unknown platform %q", in.Platform)
	}
	if p.ID != "feishu" {
		return "", "", nil
	}
	r, ok := p.region(in.Region)
	if !ok {
		return "", "", fmt.Errorf("unknown region %q", in.Region)
	}
	appID, secret := strings.TrimSpace(in.AppID), strings.TrimSpace(in.BotToken)
	if appID == "" || secret == "" {
		return "", "", errors.New("the App ID and App Secret are required")
	}
	base = strings.TrimRight(r.Domain, "/")
	token, err = feishuTenantToken(ctx, base, appID, secret)
	if err != nil {
		return "", "", errors.New(strings.ReplaceAll(err.Error(), secret, "***"))
	}
	return base, token, nil
}

// Chats lists the groups the bot is in, for platforms that can list them.
func (s *Service) Chats(ctx context.Context, in Check) (ChatList, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	base, token, err := s.directory(ctx, in)
	if err != nil {
		return ChatList{}, err
	}
	if base == "" {
		return ChatList{Chats: []Chat{}, Hint: HintNoList}, nil
	}
	auth := map[string]string{"Authorization": "Bearer " + token}
	out := ChatList{Chats: []Chat{}}
	// A missing display name must not prevent managing groups by ID.
	if in.ID != "" {
		short, cancel := context.WithTimeout(ctx, 2*time.Second)
		out.Bot, _ = feishuBotName(short, base, token)
		cancel()
	}
	page := ""
	for len(out.Chats) < maxChats {
		q := url.Values{"page_size": {"100"}}
		if page != "" {
			q.Set("page_token", page)
		}
		var res struct {
			Code int `json:"code"`
			Data struct {
				Items []struct {
					ChatID      string `json:"chat_id"`
					Name        string `json:"name"`
					Description string `json:"description"`
					External    bool   `json:"external"`
					Status      string `json:"chat_status"`
				} `json:"items"`
				HasMore   bool   `json:"has_more"`
				PageToken string `json:"page_token"`
			} `json:"data"`
		}
		if _, err := call(ctx, "GET", base+"/open-apis/im/v1/chats?"+q.Encode(), auth, nil, &res); err != nil {
			return ChatList{}, err
		}
		if res.Code != 0 {
			// 99991672: the app has not been granted the API's scope;
			// 99991676: the token lacks it. The person grants
			// im:chat:readonly (and publishes a version), or pastes the id.
			if res.Code == 99991672 || res.Code == 99991676 {
				return ChatList{Bot: out.Bot, Chats: []Chat{}, Hint: HintNoPermission}, nil
			}
			return ChatList{}, fmt.Errorf("%d: groups could not be listed", res.Code)
		}
		for _, it := range res.Data.Items {
			if it.ChatID == "" || (it.Status != "" && it.Status != "normal") {
				continue // dissolved groups
			}
			out.Chats = append(out.Chats, Chat{ID: it.ChatID, Name: it.Name, Description: it.Description, External: it.External})
		}
		if !res.Data.HasMore || res.Data.PageToken == "" {
			break
		}
		page = res.Data.PageToken
	}
	if len(out.Chats) == 0 {
		out.Hint = HintNotInGroups
	}
	return out, nil
}

// MemberQuery reads a single group, including during setup before saving.
type MemberQuery struct {
	Check
	ChatID    string `json:"chatId"`
	PageToken string `json:"pageToken,omitempty"`
}

type ChatMember struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type MemberList struct {
	Members       []ChatMember `json:"members"`
	NextPageToken string       `json:"nextPageToken,omitempty"`
	Hint          string       `json:"hint,omitempty"`
}

var chatIDPattern = regexp.MustCompile(`^oc_[a-zA-Z0-9_-]+$`)
var openIDPattern = regexp.MustCompile(`^ou_[a-zA-Z0-9_-]+$`)

// Members is read-only. Never import a group into the allow list, even if
// the app can see every member. Keep pagination under the caller's control.
func (s *Service) Members(ctx context.Context, in MemberQuery) (MemberList, error) {
	if !chatIDPattern.MatchString(in.ChatID) {
		return MemberList{}, errors.New("invalid chat_id")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	base, token, err := s.directory(ctx, in.Check)
	if err != nil {
		return MemberList{}, err
	}
	out := MemberList{Members: []ChatMember{}}
	if base == "" {
		out.Hint = HintNoList
		return out, nil
	}
	q := url.Values{"member_id_type": {"open_id"}, "page_size": {"100"}}
	if in.PageToken != "" {
		q.Set("page_token", in.PageToken)
	}
	var res struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				Type string `json:"member_id_type"`
				ID   string `json:"member_id"`
				Name string `json:"name"`
			} `json:"items"`
			HasMore   bool   `json:"has_more"`
			PageToken string `json:"page_token"`
			Limited   bool   `json:"trigger_security_conf_limit"`
		} `json:"data"`
	}
	addr := base + "/open-apis/im/v1/chats/" + in.ChatID + "/members?" + q.Encode()
	status, err := call(ctx, "GET", addr, map[string]string{"Authorization": "Bearer " + token}, nil, &res)
	if err != nil {
		return MemberList{}, err
	}
	if res.Code == 99991672 || res.Code == 99991676 {
		out.Hint = HintNoPermission
		return out, nil
	}
	if res.Code != 0 || status != 200 {
		return MemberList{}, fmt.Errorf("%d: group members could not be listed", res.Code)
	}
	seen := make(map[string]bool)
	for _, m := range res.Data.Items {
		if (m.Type != "" && m.Type != "open_id") || !openIDPattern.MatchString(m.ID) || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out.Members = append(out.Members, ChatMember{ID: m.ID, Name: strings.TrimSpace(m.Name)})
	}
	if res.Data.HasMore && res.Data.PageToken != "" && res.Data.PageToken != in.PageToken {
		out.NextPageToken = res.Data.PageToken
	} else if res.Data.Limited || res.Data.HasMore {
		out.Hint = "limited"
	}
	return out, nil
}
