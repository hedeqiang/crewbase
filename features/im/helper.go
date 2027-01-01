package im

import (
	"context"
	"sync"
)

// PlatformCredentials holds the resolved credentials and endpoint settings
// for one-off platform checks (credential verification, directory listing)
// before or without starting a live gateway.
type PlatformCredentials struct {
	Domain   string         // open-platform base URL (e.g. Feishu / Lark region domain)
	AppID    string         // platform app id (Feishu)
	BotToken string         // bot token or app secret
	AppToken string         // app-level token (Slack Socket Mode)
	Extra    map[string]any // optional overrides (e.g. apiBase / apiURL in tests)
}

// ChatInfo is a group or channel the bot can post to.
type ChatInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	External    bool   `json:"external,omitempty"`
}

// ChatListResult is returned by DirectoryHelper.ListChats.
type ChatListResult struct {
	Bot   string     `json:"bot,omitempty"`
	Chats []ChatInfo `json:"chats"`
	Hint  string     `json:"hint,omitempty"`
}

// ChatMemberInfo is a single member of a group chat.
type ChatMemberInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MemberListResult is returned by DirectoryHelper.ListMembers.
type MemberListResult struct {
	Members       []ChatMemberInfo `json:"members"`
	NextPageToken string           `json:"nextPageToken,omitempty"`
	Hint          string           `json:"hint,omitempty"`
}

// Directory hints shared between providers and imconfig (the UI translates them).
const (
	HintNoPermission = "permission" // group or member directory scope missing
	HintNotInGroups  = "empty"      // the bot is in no group yet
	HintNoList       = "unsupported"
)

// PlatformHelper verifies credentials against an IM platform using that
// provider's own SDK. Providers register themselves via RegisterHelper.
type PlatformHelper interface {
	// Verify checks credentials and returns the bot's display name.
	Verify(ctx context.Context, creds PlatformCredentials) (bot string, err error)
}

// DirectoryHelper is an optional extension of PlatformHelper for platforms
// that can list bot groups and group members (e.g. Feishu / Lark).
type DirectoryHelper interface {
	ListChats(ctx context.Context, creds PlatformCredentials, includeBotName bool) (ChatListResult, error)
	ListMembers(ctx context.Context, creds PlatformCredentials, chatID, pageToken string) (MemberListResult, error)
}

var (
	helpersMu sync.RWMutex
	helpers   = map[string]PlatformHelper{}
)

// RegisterHelper registers a PlatformHelper for platform id (e.g. "feishu",
// "slack", "discord", "telegram").
func RegisterHelper(platform string, h PlatformHelper) {
	helpersMu.Lock()
	helpers[platform] = h
	helpersMu.Unlock()
}

// LookupHelper returns the registered PlatformHelper for platform id.
func LookupHelper(platform string) (PlatformHelper, bool) {
	helpersMu.RLock()
	h, ok := helpers[platform]
	helpersMu.RUnlock()
	return h, ok
}
