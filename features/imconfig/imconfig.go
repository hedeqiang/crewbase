// Package imconfig sets up IM gateways from the UI (设置 › 即时通讯):
// pick a platform, paste the bot token(s), choose the channel and who may
// talk to Crewbase, test, enable. The tokens go to the vault
// (vault:crewbase/im-<id>-bot / -app); im.json keeps references only.
// Each enabled gateway runs as its provider plugin, loaded in a context
// that is disposed when it is disabled or changed — no restart needed.
package imconfig

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/im/discord"
	"github.com/hedeqiang/crewbase/providers/im/feishu"
	"github.com/hedeqiang/crewbase/providers/im/slack"
	"github.com/hedeqiang/crewbase/providers/im/telegram"
)

const ServiceKey = "im-config"

// Platform describes what each provider needs.
type Platform struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	App       bool   `json:"app"`      // needs a second (app-level) token: Slack socket mode
	AppID     bool   `json:"appId"`    // needs an app id: Feishu
	Channel   string `json:"channel"`  // what "channel" means here (for the form hint)
	TokenDoc  string `json:"tokenDoc"` // where to get the token
	NameEn    string `json:"nameEn,omitempty"`
	ChannelEn string `json:"channelEn,omitempty"`
	// Domain is the open platform of the provider; for a platform with
	// regions it is the first region's.
	Domain string `json:"domain,omitempty"`
	// Regions: one product, separate tenants and endpoints (飞书 in
	// mainland China, Lark elsewhere). The first is the default.
	Regions []Region `json:"regions,omitempty"`
	spec    kernel.Spec
}

// Region of a platform: where its open platform and developer console are.
type Region struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	NameEn   string `json:"nameEn,omitempty"`
	Brand    string `json:"brand"` // the product's name there (飞书 / Lark)
	BrandEn  string `json:"brandEn,omitempty"`
	Domain   string `json:"domain"`
	TokenDoc string `json:"tokenDoc"`
}

// region of p by id ("" = the default); ok is false for an unknown id.
func (p Platform) region(id string) (Region, bool) {
	if len(p.Regions) == 0 {
		return Region{Domain: p.Domain, TokenDoc: p.TokenDoc}, id == ""
	}
	if id == "" {
		return p.Regions[0], true
	}
	for _, r := range p.Regions {
		if r.ID == id {
			return r, true
		}
	}
	return Region{}, false
}

// Platforms supported by the setup form.
var Platforms = []Platform{
	{ID: "slack", Name: "Slack", App: true, Channel: "频道 ID（C…）", ChannelEn: "Channel ID (C…)", TokenDoc: "https://api.slack.com/apps", spec: slack.Plugin},
	{ID: "telegram", Name: "Telegram", Channel: "群组 / 对话 ID（-100…）", ChannelEn: "Group / chat ID (-100…)", TokenDoc: "https://t.me/BotFather", spec: telegram.Plugin},
	{ID: "discord", Name: "Discord", Channel: "频道 ID", ChannelEn: "Channel ID", TokenDoc: "https://discord.com/developers/applications", spec: discord.Plugin},
	{ID: "feishu", Name: "飞书 / Lark", NameEn: "Feishu / Lark", AppID: true, Channel: "群 chat_id（oc_…）", ChannelEn: "Group chat_id (oc_…)",
		TokenDoc: "https://open.feishu.cn/app", Domain: "https://open.feishu.cn", spec: feishu.Plugin,
		Regions: []Region{
			{ID: "cn", Name: "中国大陆", NameEn: "Mainland China", Brand: "飞书", BrandEn: "Feishu", Domain: "https://open.feishu.cn", TokenDoc: "https://open.feishu.cn/app"},
			{ID: "intl", Name: "国际版", NameEn: "International", Brand: "Lark", BrandEn: "Lark", Domain: "https://open.larksuite.com", TokenDoc: "https://open.larksuite.com/app"},
		}},
}

// legacy maps a platform id merged into another to (platform, region):
// "lark" was its own entry before 飞书 / Lark became one platform with a
// region.
func legacy(id, region string) (string, string) {
	if id == "lark" {
		if region == "" {
			region = "intl"
		}
		return "feishu", region
	}
	return id, region
}

// normalize upgrades a saved gateway: a "lark" gateway is the merged
// platform in the international region, a region-less 飞书 one is in
// mainland China. Its id — and so its vault items, thread file and
// notification column — stays the same.
func normalize(g Gateway) Gateway {
	g.Platform, g.Region = legacy(g.Platform, g.Region)
	p, ok := platform(g.Platform)
	if !ok || len(p.Regions) == 0 {
		g.Region = ""
		return g
	}
	if _, ok := p.region(g.Region); !ok || g.Region == "" {
		g.Region = p.Regions[0].ID
	}
	return g
}

func platform(id string) (Platform, bool) {
	for _, p := range Platforms {
		if p.ID == id {
			return p, true
		}
	}
	return Platform{}, false
}

// Gateway is one configured gateway (no token values).
type Gateway struct {
	ChatMode      string              `json:"chatMode,omitempty"`
	NotifyTarget  string              `json:"notifyTarget,omitempty"`
	PrivateScope  string              `json:"privateScope,omitempty"`
	BotName       string              `json:"botName,omitempty"`
	Approvers     []string            `json:"approvers"`
	ChatUsers     map[string][]string `json:"chatUsers,omitempty"`
	AllowChats    []string            `json:"allowChats,omitempty"`
	PrimaryGroups []string            `json:"primaryGroups,omitempty"`
	BriefOnly     bool                `json:"briefOnly,omitempty"`
	ID            string              `json:"id"`
	Platform      string              `json:"platform"`
	Channel       string              `json:"channel"`
	AllowUsers    []string            `json:"allowUsers"`
	AppID         string              `json:"appId,omitempty"`
	Region        string              `json:"region,omitempty"` // platforms with regions (飞书 / Lark)
	RelayReplies  bool                `json:"relayReplies"`
	Approvals     bool                `json:"approvals"`
	Enabled       bool                `json:"enabled"`
	Created       time.Time           `json:"created"`
	// Listen: an agent follows the channel without being @'d.
	Listen *im.Listen `json:"listen,omitempty"`
	// Team: only this team's agents can be addressed from the chat.
	Team string `json:"team,omitempty"`
	// DefaultAgent takes direct messages and "@bot …" naming no agent.
	DefaultAgent string `json:"defaultAgent,omitempty"`
	// ChatAgents holds per-group overrides for Feishu and Lark.
	ChatAgents map[string]im.GroupAgents `json:"chatAgents,omitempty"`
}

// Input creates or edits a gateway; tokens are write-only.
type Input struct {
	ChatMode      string              `json:"chatMode"`
	NotifyTarget  string              `json:"notifyTarget"`
	BotName       string              `json:"botName"`
	Approvers     []string            `json:"approvers"`
	ChatUsers     map[string][]string `json:"chatUsers,omitempty"`
	AllowChats    []string            `json:"allowChats"`
	PrimaryGroups []string            `json:"primaryGroups,omitempty"`
	BriefOnly     *bool               `json:"briefOnly"`
	Platform      string              `json:"platform"`
	Channel       string              `json:"channel"`
	AllowUsers    []string            `json:"allowUsers"`
	AppID         string              `json:"appId"`
	Region        string              `json:"region"` // "" = unchanged (new gateway: the default)
	RelayReplies  *bool               `json:"relayReplies"`
	Approvals     *bool               `json:"approvals"`
	Enabled       *bool               `json:"enabled"`
	BotToken      string              `json:"botToken"`
	AppToken      string              `json:"appToken"`
	// Listen sets listening in; an empty agent turns it off. nil = unchanged.
	Listen *im.Listen `json:"listen"`
	// Team binds the chat to a team ("" = any agent). nil = unchanged.
	Team *string `json:"team"`
	// DefaultAgent ("" = none). nil = unchanged.
	DefaultAgent *string `json:"defaultAgent"`
	// ChatAgents patches only the supplied group IDs.
	ChatAgents map[string]im.GroupAgents `json:"chatAgents,omitempty"`
}

type PrivateLink struct {
	ID   string    `json:"id"`
	User string    `json:"user"`
	At   time.Time `json:"at"`
}

// View is a gateway with whether its tokens are stored.
type View struct {
	Gateway
	PrivateLink    *PrivateLink       `json:"privateLink,omitempty"`
	CanPair        bool               `json:"canPair,omitempty"`
	BriefRuns      []im.BriefRun      `json:"briefRuns,omitempty"`
	DeliveryIssues []im.DeliveryIssue `json:"deliveryIssues,omitempty"`
	HasToken       bool               `json:"hasToken"`
	HasAppToken    bool               `json:"hasAppToken"`
	Running        bool               `json:"running"`
	// Connected: the provider reached the platform (Error says why not).
	Connected bool   `json:"connected"`
	Error     string `json:"error,omitempty"`
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func botRef(id string) string { return "vault:crewbase/im-" + id + "-bot" }
func appRef(id string) string { return "vault:crewbase/im-" + id + "-app" }

// Service is the `im-config` service.
type Service struct {
	c    *kernel.Context
	path string
	// extra config merged into every provider config (tests: apiBase)
	extra map[string]any

	editMu sync.Mutex // serialize read-modify-write patches and remounts
	mu     sync.Mutex
	items  map[string]Gateway
	live   map[string]string // id → loaded plugin id
	errs   map[string]string
}

func (s *Service) creds() (*credentials.Service, error) {
	cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
	if !ok {
		return nil, errors.New("the credentials service is not available")
	}
	return cs, nil
}

func (s *Service) load() error {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []Gateway
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("im.json: %w", err)
	}
	for _, g := range list {
		s.items[g.ID] = normalize(g) // written in the new shape on the next save
	}
	return nil
}

func (s *Service) saveLocked() error {
	list := make([]Gateway, 0, len(s.items))
	for _, g := range s.items {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Created.Before(list[j].Created) })
	b, _ := json.MarshalIndent(list, "", "  ")
	return atomicfile.WriteFile(s.path, b, 0o600)
}

func cleanUsers(xs []string) []string {
	var out []string
	for _, x := range xs {
		for _, p := range strings.FieldsFunc(x, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '，' }) {
			if p != "" && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// pluginID of a gateway's provider plugin instance.
func pluginID(id string) string { return "im-ui-" + id }

// mount (re)loads the provider plugin for g.
func (s *Service) mount(g Gateway) {
	s.unmount(g.ID)
	if !g.Enabled {
		return
	}
	p, ok := platform(g.Platform)
	if !ok {
		return
	}
	cfg := map[string]any{
		"chatMode": g.ChatMode, "notifyTarget": g.NotifyTarget, "privateScope": g.PrivateScope,
		"chatAgents": g.ChatAgents,
		"approvers":  g.Approvers, "chatUsers": g.ChatUsers, "allowChats": g.AllowChats, "briefOnly": g.BriefOnly, "primaryGroups": g.PrimaryGroups,
		"name": g.ID, "channel": g.Channel, "allowUsers": g.AllowUsers, "relayReplies": g.RelayReplies,
		"approvals": g.Approvals, "botTokenRef": botRef(g.ID), "stateDir": filepath.Dir(s.path),
	}
	if p.App {
		cfg["appTokenRef"] = appRef(g.ID)
	}
	if p.AppID {
		cfg["appId"] = g.AppID
	}
	if r, _ := p.region(g.Region); r.Domain != "" {
		cfg["domain"] = r.Domain
	}
	if g.Listen != nil {
		cfg["listen"] = g.Listen
	}
	if g.Team != "" {
		cfg["team"] = g.Team
	}
	if g.DefaultAgent != "" {
		cfg["defaultAgent"] = g.DefaultAgent
	}
	for k, v := range s.extra {
		cfg[k] = v
	}
	id := pluginID(g.ID)
	_, err := s.c.Host().Load(p.spec, kernel.LoadOptions{ID: id, Config: cfg})
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.errs[g.ID] = err.Error()
		return
	}
	if info, _ := s.c.Host().Plugin(id); info.State == kernel.StateFailed {
		s.errs[g.ID] = info.Error
	} else {
		delete(s.errs, g.ID)
	}
	s.live[g.ID] = id
}

func (s *Service) unmount(id string) {
	s.mu.Lock()
	pid, ok := s.live[id]
	delete(s.live, id)
	s.mu.Unlock()
	if ok {
		s.c.Host().Unload(pid)
	}
}

// Empty mode keeps the exact semantics of pre-existing gateways. Switching
// to the explicit group modes must never turn an empty list into all chats.
func (g *Gateway) configureChats(prev Gateway, in Input) error {
	if in.ChatMode != "" {
		g.ChatMode = in.ChatMode
	}
	if in.NotifyTarget != "" {
		g.NotifyTarget = in.NotifyTarget
	} else if (g.ChatMode == "private" && g.NotifyTarget == "group") || (g.ChatMode == "groups" && g.NotifyTarget == "private") {
		// Never redirect an existing notification to a new audience implicitly.
		g.NotifyTarget = "off"
	}
	if prev.AppID != g.AppID || prev.Region != g.Region {
		g.PrivateScope, g.BotName = "", ""
	}
	if in.BotName != "" {
		g.BotName = strings.TrimSpace(in.BotName)
	}
	if g.ChatMode == "" && g.NotifyTarget == "" {
		return nil
	}
	if g.Platform != "feishu" {
		return errors.New("chat modes require Feishu or Lark")
	}
	switch g.ChatMode {
	case "private", "both":
		if g.PrivateScope == "" {
			g.PrivateScope = rand.Text()
		}
		if g.ChatMode == "private" {
			g.Channel, g.DefaultAgent, g.Team, g.Listen = "", "", "", nil
			g.AllowUsers, g.AllowChats, g.ChatUsers = []string{}, nil, nil
			g.PrimaryGroups, g.Approvers = nil, nil
		}
		g.RelayReplies, g.BriefOnly = true, false
	case "groups":
		g.PrivateScope = ""
	default:
		return errors.New("unknown chat mode")
	}
	if g.ChatMode != "private" && len(g.AllowChats) == 0 {
		return errors.New("select at least one allowed group")
	}
	if g.NotifyTarget == "" {
		g.NotifyTarget = "off"
		if g.ChatMode != "private" {
			g.NotifyTarget = "group"
		}
	}
	switch g.NotifyTarget {
	case "private":
		if g.PrivateScope == "" {
			return errors.New("private notifications require private chat")
		}
		g.Approvals = false
	case "group":
		if g.Channel == "" {
			return errors.New("select a group for notifications")
		}
	case "off":
		g.Approvals = false
	default:
		return errors.New("unknown notification destination")
	}
	return nil
}

// Save creates or updates a gateway.
func (s *Service) Save(id string, in Input) (View, error) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	in.Platform, in.Region = legacy(in.Platform, in.Region)
	if id == "" {
		id = in.Platform
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if !idRe.MatchString(id) {
		return View{}, errors.New("id must be lower-case letters, digits and dashes")
	}
	s.mu.Lock()
	prev, exists := s.items[id]
	s.mu.Unlock()
	g := prev
	if !exists {
		p, ok := platform(in.Platform)
		if !ok {
			return View{}, fmt.Errorf("unknown platform %q", in.Platform)
		}
		g = Gateway{ID: id, Platform: p.ID, Created: time.Now().UTC(), RelayReplies: true, Approvals: true, Enabled: true}
	}
	p, _ := platform(g.Platform)
	if in.Channel != "" || !exists {
		g.Channel = strings.TrimSpace(in.Channel)
	}
	if in.AllowChats != nil {
		g.AllowChats = cleanUsers(in.AllowChats)
	}
	if in.PrimaryGroups != nil {
		g.PrimaryGroups = cleanUsers(in.PrimaryGroups)
	}
	if in.BriefOnly != nil {
		g.BriefOnly = *in.BriefOnly
	}
	if in.AllowUsers != nil {
		g.AllowUsers = cleanUsers(in.AllowUsers)
	}
	if in.Approvers != nil {
		g.Approvers = cleanUsers(in.Approvers)
	}
	if in.ChatUsers != nil {
		g.ChatUsers = make(map[string][]string, len(in.ChatUsers))
		for chat, users := range in.ChatUsers {
			if chat == "" || strings.TrimSpace(chat) != chat {
				return View{}, errors.New("invalid chat for member list")
			}
			g.ChatUsers[chat] = cleanUsers(users)
		}
	}
	if g.AllowUsers == nil {
		g.AllowUsers = []string{}
	}
	if p.AppID && (in.AppID != "" || !exists) {
		g.AppID = strings.TrimSpace(in.AppID)
	}
	if len(p.Regions) > 0 && (in.Region != "" || !exists) {
		r, ok := p.region(in.Region)
		if !ok {
			return View{}, fmt.Errorf("unknown region %q", in.Region)
		}
		g.Region = r.ID
	}
	if in.RelayReplies != nil {
		g.RelayReplies = *in.RelayReplies
	}
	if in.Approvals != nil {
		g.Approvals = *in.Approvals
	}
	if in.Enabled != nil {
		g.Enabled = *in.Enabled
	}
	if in.Team != nil {
		g.Team = strings.TrimSpace(*in.Team) // "" = any agent; "default" = the default team
	}
	if in.DefaultAgent != nil {
		g.DefaultAgent = strings.TrimSpace(*in.DefaultAgent)
	}
	if in.Listen != nil {
		if strings.TrimSpace(in.Listen.Agent) == "" {
			g.Listen = nil
		} else {
			l := *in.Listen
			l.Agent = strings.TrimSpace(l.Agent)
			l.Keywords = cleanUsers(l.Keywords) // same splitting: commas, spaces
			g.Listen = &l
		}
	}
	if err := g.configureChats(prev, in); err != nil {
		return View{}, err
	}
	if err := g.patchChatAgents(in.ChatAgents); err != nil {
		return View{}, err
	}
	if g.ChatMode == "both" {
		if dm, _ := s.privateContact(g); dm != "" && slices.Contains(g.AllowChats, dm) {
			return View{}, errors.New("a paired private chat cannot be an allowed group")
		}
	}
	for _, chat := range g.PrimaryGroups {
		if !g.BriefOnly || !slices.Contains(g.AllowChats, chat) || len(g.ChatUsers[chat]) == 0 || len(g.AllowUsers) == 0 {
			return View{}, errors.New("primary groups require a restricted Feishu gateway, explicit chats and members")
		}
	}
	if g.BriefOnly {
		if g.Platform != "feishu" || g.DefaultAgent == "" || !g.RelayReplies {
			return View{}, errors.New("brief-only mode requires Feishu, a default agent and replies")
		}
		g.Approvals = false
	}
	if len(g.AllowChats) > 0 && !slices.Contains(g.AllowChats, g.Channel) {
		return View{}, errors.New("channel must be in allowed chats")
	}
	if g.Channel == "" && g.ChatMode != "private" {
		return View{}, errors.New("a channel is required")
	}
	if p.AppID && g.AppID == "" {
		return View{}, errors.New("an app id is required")
	}
	cs, err := s.creds()
	if err != nil {
		return View{}, err
	}
	if in.BotToken != "" {
		if err := cs.Set(botRef(id), strings.TrimSpace(in.BotToken)); err != nil {
			return View{}, err
		}
	}
	if in.AppToken != "" {
		if err := cs.Set(appRef(id), strings.TrimSpace(in.AppToken)); err != nil {
			return View{}, err
		}
	}
	if !s.hasRef(botRef(id)) {
		return View{}, errors.New("a bot token is required")
	}
	if p.App && !s.hasRef(appRef(id)) {
		return View{}, errors.New("an app-level token is required")
	}
	s.mu.Lock()
	s.items[id] = g
	err = s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return View{}, err
	}
	s.mount(g)
	if exists && (prev.PrivateScope != g.PrivateScope || prev.ChatMode == "" && g.ChatMode != "" || prev.AppID != g.AppID || prev.Region != g.Region) {
		s.forgetPrivate(prev)
	}
	return s.view(g), nil
}

func (s *Service) forgetPrivate(g Gateway) {
	if p, ok := kernel.Lookup[interface{ ForgetPrivate(string, string) error }](s.c, "primary"); ok && g.ID != "" {
		if err := p.ForgetPrivate(g.ID, g.PrivateScope); err != nil {
			s.c.Log().Warn("could not remove inactive IM link", "gateway", g.ID, "err", err)
		}
	}
}

func (s *Service) hasRef(ref string) bool {
	cs, err := s.creds()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, err := cs.Resolve(ctx, ref)
	return err == nil && v != ""
}

// Remove deletes a gateway and its tokens.
func (s *Service) Remove(id string) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	s.mu.Lock()
	prev, ok := s.items[id]
	if ok {
		delete(s.items, id)
	}
	err := s.saveLocked()
	s.mu.Unlock()
	if !ok {
		return os.ErrNotExist
	}
	s.unmount(id)
	s.forgetPrivate(prev)
	if cs, cerr := s.creds(); cerr == nil {
		_ = cs.Delete(botRef(id))
		_ = cs.Delete(appRef(id))
	}
	return err
}

func (s *Service) privateContact(g Gateway) (string, *PrivateLink) {
	if g.PrivateScope != "" {
		if p, ok := kernel.Lookup[interface {
			PrivateContact(string, string) (string, string, string, time.Time)
		}](s.c, "primary"); ok {
			if chat, user, id, at := p.PrivateContact(g.ID, g.PrivateScope); id != "" {
				return chat, &PrivateLink{ID: id, User: user, At: at}
			}
		}
	}
	return "", nil
}

func (s *Service) view(g Gateway) View {
	v := View{Gateway: g, HasToken: s.hasRef(botRef(g.ID))}
	_, v.PrivateLink = s.privateContact(g)
	if p, _ := platform(g.Platform); p.App {
		v.HasAppToken = s.hasRef(appRef(g.ID))
	}
	s.mu.Lock()
	_, v.Running = s.live[g.ID]
	v.Error = s.errs[g.ID]
	s.mu.Unlock()
	if v.Running && v.Error == "" {
		if gw, ok := kernel.Lookup[*im.Gateway](s.c, im.ServicePrefix+g.ID); ok {
			st := gw.Status()
			v.Connected, v.Error = st.Connected, st.Error
			_, v.CanPair = gw.PairingScope()
			v.BriefRuns = gw.BriefRuns()
			v.DeliveryIssues = gw.DeliveryIssues()
		}
	}
	return v
}

// List returns the configured gateways.
func (s *Service) List() []View {
	s.mu.Lock()
	list := make([]Gateway, 0, len(s.items))
	for _, g := range s.items {
		list = append(list, g)
	}
	s.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].Created.Before(list[j].Created) })
	out := make([]View, 0, len(list))
	for _, g := range list {
		out = append(out, s.view(g))
	}
	return out
}

// Config of the plugin.
type Config struct {
	Dir string `json:"dir"`
	// Provider is merged into each gateway's provider config (e.g. a test
	// apiBase); not exposed in the UI.
	Provider map[string]any `json:"provider,omitempty"`
}

// Plugin manages UI-configured IM gateways and exposes:
//
//	GET    /api/im/config                      → {platforms, gateways}
//	POST   /api/im/config/chats   Check        list bot groups
//	POST   /api/im/config/members MemberQuery  list group members
//	POST   /api/im/config/verify  Check        check credentials (nothing saved)
//	PUT    /api/im/config/{id}    Input        create / update (tokens write-only)
//	DELETE /api/im/config/{id}                 remove (and its tokens)
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/im-config",
	Inject:      []string{gateway.ServiceKey, credentials.ServiceKey},
	Description: "Set up IM gateways (Slack, Telegram, Discord, 飞书 / Lark) from the UI; tokens in the vault.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		if cfg.Dir == "" {
			return errors.New("im-config needs a dir")
		}
		s := &Service{c: c, path: filepath.Join(cfg.Dir, "im.json"), extra: cfg.Provider, items: map[string]Gateway{}, live: map[string]string{}, errs: map[string]string{}}
		if err := s.load(); err != nil {
			return err
		}
		c.Defer(func() {
			s.mu.Lock()
			ids := make([]string, 0, len(s.live))
			for id := range s.live {
				ids = append(ids, id)
			}
			s.mu.Unlock()
			for _, id := range ids {
				s.unmount(id)
			}
		})
		for _, g := range s.List() {
			s.mount(g.Gateway)
		}
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/im/config",
			Handle: func(context.Context, *gateway.Request) (any, error) {
				return map[string]any{"platforms": Platforms, "gateways": s.List()}, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/im/config/verify",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var in Check
				if err := r.Decode(&in); err != nil {
					return nil, err
				}
				return gateway.ClientResult(s.Verify(ctx, in))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/im/config/chats",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var in Check
				if err := r.Decode(&in); err != nil {
					return nil, err
				}
				return gateway.ClientResult(s.Chats(ctx, in))
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/im/config/members",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var in MemberQuery
				if err := r.Decode(&in); err != nil {
					return nil, err
				}
				return gateway.ClientResult(s.Members(ctx, in))
			}})
		g.Handle(c, gateway.Route{Method: "PUT", Path: "/api/im/config/{id}",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var in Input
				if err := r.Decode(&in); err != nil {
					return nil, err
				}
				return gateway.ClientResult(s.Save(r.Params["id"], in))
			}})
		g.Handle(c, gateway.Route{Method: "DELETE", Path: "/api/im/config/{id}",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				if err := s.Remove(r.Params["id"]); err != nil {
					if errors.Is(err, os.ErrNotExist) {
						return nil, gateway.NotFound()
					}
					return nil, err
				}
				return nil, nil
			}})
		return c.Provide(ServiceKey, s)
	},
})
