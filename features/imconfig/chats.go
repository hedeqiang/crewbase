package imconfig

// Picking the group in the connect dialog instead of pasting its id: for
// platforms that implement im.DirectoryHelper (飞书 / Lark), the provider's
// SDK lists the groups the bot is in and the members of a group. Nothing is
// stored and nothing is sent to the groups.
//
//	POST /api/im/config/chats    {platform, region, appId, botToken, id}
//	  → {bot?, chats: [{id, name, description, external}], hint?}
//	POST /api/im/config/members  {platform, region, appId, botToken, id, chatId, pageToken}
//	  → {members: [{id, name}], nextPageToken?, hint?}

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/im"
)

// Chat is a group the bot can post to.
type Chat = im.ChatInfo

// ChatList is what the dialog shows. Hint names what to do when the list
// cannot be read (a missing permission) or is empty; the dialog still
// accepts a pasted id then.
type ChatList = im.ChatListResult

// Hints the UI words (it translates them).
const (
	HintNoPermission = im.HintNoPermission // group or member directory scope missing
	HintNotInGroups  = im.HintNotInGroups  // the bot is in no group yet
	HintNoList       = im.HintNoList
)

// Both directories use the bot's own app. Open IDs from a personal
// Lark login or another application cannot identify this bot's senders.
func (s *Service) directory(in Check) (im.DirectoryHelper, im.PlatformCredentials, error) {
	if in.ID != "" && in.BotToken == "" {
		saved := s.fill(Check{ID: in.ID})
		in.Platform, in.Region = legacy(in.Platform, in.Region)
		if (in.Platform != "" && in.Platform != saved.Platform) || (in.Region != "" && in.Region != saved.Region) || (in.AppID != "" && in.AppID != saved.AppID) {
			return nil, im.PlatformCredentials{}, errors.New("the App Secret is required for a different app or region")
		}
		in = saved
	} else {
		in = s.fill(in)
	}
	p, ok := platform(in.Platform)
	if !ok {
		return nil, im.PlatformCredentials{}, fmt.Errorf("unknown platform %q", in.Platform)
	}
	helper, ok := im.LookupHelper(p.ID)
	if !ok {
		return nil, im.PlatformCredentials{}, nil
	}
	dir, ok := helper.(im.DirectoryHelper)
	if !ok {
		return nil, im.PlatformCredentials{}, nil
	}
	r, ok := p.region(in.Region)
	if !ok {
		return nil, im.PlatformCredentials{}, fmt.Errorf("unknown region %q", in.Region)
	}
	appID, secret := strings.TrimSpace(in.AppID), strings.TrimSpace(in.BotToken)
	if (p.AppID && appID == "") || secret == "" {
		return nil, im.PlatformCredentials{}, errors.New("the App ID and App Secret are required")
	}
	return dir, im.PlatformCredentials{
		Domain:   r.Domain,
		AppID:    appID,
		BotToken: secret,
		AppToken: strings.TrimSpace(in.AppToken),
		Extra:    s.extra,
	}, nil
}

// Chats lists the groups the bot is in, for platforms that can list them.
func (s *Service) Chats(ctx context.Context, in Check) (ChatList, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	dir, creds, err := s.directory(in)
	if err != nil {
		return ChatList{}, err
	}
	if dir == nil {
		return ChatList{Chats: []Chat{}, Hint: HintNoList}, nil
	}
	out, err := dir.ListChats(ctx, creds, in.ID != "")
	if err != nil {
		return ChatList{}, errors.New(scrubSecrets(err.Error(), creds.BotToken, creds.AppToken))
	}
	return out, nil
}

// MemberQuery reads a single group, including during setup before saving.
type MemberQuery struct {
	Check
	ChatID    string `json:"chatId"`
	PageToken string `json:"pageToken,omitempty"`
}

type ChatMember = im.ChatMemberInfo

type MemberList = im.MemberListResult

var chatIDPattern = regexp.MustCompile(`^oc_[a-zA-Z0-9_-]+$`)

// Members is read-only. Never import a group into the allow list, even if
// the app can see every member. Keep pagination under the caller's control.
func (s *Service) Members(ctx context.Context, in MemberQuery) (MemberList, error) {
	if !chatIDPattern.MatchString(in.ChatID) {
		return MemberList{}, errors.New("invalid chat_id")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	dir, creds, err := s.directory(in.Check)
	if err != nil {
		return MemberList{}, err
	}
	if dir == nil {
		return MemberList{Members: []ChatMember{}, Hint: HintNoList}, nil
	}
	out, err := dir.ListMembers(ctx, creds, in.ChatID, in.PageToken)
	if err != nil {
		return MemberList{}, errors.New(scrubSecrets(err.Error(), creds.BotToken, creds.AppToken))
	}
	return out, nil
}
