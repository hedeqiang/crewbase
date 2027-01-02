package anthropic

// Native tool search and prompt-cache breakpoints.
//
// Tool search (tool_search_tool_bm25_20251119, GA, no beta header): every
// tool is sent on every request; the ones the agent loop deferred
// (llm.ToolSchema.Deferred) carry defer_loading: true and stay out of the
// model's context until its search returns a tool_reference to them. The
// search runs on Anthropic's side: the response carries server_tool_use
// and tool_search_tool_result blocks that must be sent back unchanged, so
// they are recorded as llm.PartProviderBlock parts (the block's JSON in
// Meta[MetaBlock]), plus a llm.PartServerTool summary for people and the
// agent loop (which tools were loaded).
//
// Cache breakpoints (at most 4; prefix order tools → system → messages):
// the last non-deferred tool (deferred tools cannot carry cache_control
// and are not part of the cached prefix anyway), up to two system blocks
// (the stable prefix and trailing volatile block when SystemParts are
// provided), and the last block of the last message so a tool loop reuses
// its history.

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"

	"github.com/hedeqiang/crewbase/core/llm"
)

// MetaBlock is the Part.Meta key of a provider block's JSON.
const MetaBlock = "anthropic:block"

// MaxCacheBreakpoints is the API's limit of cache_control blocks.
const MaxCacheBreakpoints = 4

var claudeVersion = regexp.MustCompile(`^claude-(opus|sonnet|haiku)-(\d+)(?:-(\d{1,2}))?(?:-|$)`)

// SearchesTools reports whether model takes the tool search tool: Claude
// Opus / Sonnet / Haiku 4.5 and later, and the Fable / Mythos families
// (platform docs, tool search model compatibility). The "toolSearch"
// provider option forces it on or off (e.g. for a compatible endpoint).
func (a *Adapter) SearchesTools(model string) bool {
	if a.toolSearch != nil {
		return *a.toolSearch
	}
	if model == "" {
		model = a.defModel
	}
	if strings.HasPrefix(model, "claude-fable") || strings.HasPrefix(model, "claude-mythos") {
		return true
	}
	m := claudeVersion.FindStringSubmatch(model)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[2])
	minor := 0
	if m[3] != "" {
		minor, _ = strconv.Atoi(m[3])
	}
	return major > 4 || (major == 4 && minor >= 5)
}

// toolSearchEntry is the tools entry of the BM25 tool search tool.
func toolSearchEntry() sdk.ToolUnionParam {
	return sdk.ToolUnionParam{OfToolSearchToolBm25_20251119: &sdk.ToolSearchToolBm25_20251119Param{
		Type: sdk.ToolSearchToolBm25_20251119TypeToolSearchToolBm25_20251119,
	}}
}

// isVolatileSystemPart reports whether a named system part changes across
// turns or steps (memory files or per-request middleware additions). Static
// parts before the first volatile part form a stable cached prefix.
func isVolatileSystemPart(name string) bool {
	switch name {
	case "agent-memory", "team-memory", "working-memory", "additions":
		return true
	}
	return false
}

// buildSystemBlocks converts req's system prompt into Anthropic system text
// blocks. When req.SystemParts is populated, non-empty parts are split at the
// first volatile part into a stable prefix block and a trailing volatile block
// (preserving "\n\n" separators). When req.SystemParts is empty, req.System is
// sent as a single block for backward compatibility.
//
// stableIdx is the index of the stable prefix block, or -1 if no distinct
// stable prefix precedes volatile content.
func buildSystemBlocks(req llm.Request) (blocks []sdk.TextBlockParam, stableIdx int) {
	stableIdx = -1
	if len(req.SystemParts) > 0 {
		var prefix, tail []string
		inTail := false
		for _, part := range req.SystemParts {
			if strings.TrimSpace(part.Text) == "" {
				continue
			}
			if !inTail && isVolatileSystemPart(part.Name) {
				inTail = true
			}
			if inTail {
				tail = append(tail, part.Text)
			} else {
				prefix = append(prefix, part.Text)
			}
		}
		switch {
		case len(prefix) > 0 && len(tail) > 0:
			return []sdk.TextBlockParam{
				{Text: strings.Join(prefix, "\n\n")},
				{Text: strings.Join(tail, "\n\n")},
			}, 0
		case len(prefix) > 0:
			return []sdk.TextBlockParam{{Text: strings.Join(prefix, "\n\n")}}, 0
		case len(tail) > 0:
			return []sdk.TextBlockParam{{Text: strings.Join(tail, "\n\n")}}, -1
		}
	}
	if req.System != "" {
		return []sdk.TextBlockParam{{Text: req.System}}, -1
	}
	return nil, -1
}

// placeSystemBreakpoints marks at most budget system blocks with cache_control
// (never exceeding 2 system breakpoints): the stable prefix block and the
// trailing block when both exist and budget permits. Returns how many
// breakpoints were placed.
func placeSystemBreakpoints(blocks []sdk.TextBlockParam, stableIdx, budget int) int {
	if len(blocks) == 0 || budget <= 0 {
		return 0
	}
	if len(blocks) == 1 {
		blocks[0].CacheControl = sdk.NewCacheControlEphemeralParam()
		return 1
	}
	if budget == 1 {
		idx := len(blocks) - 1
		if stableIdx >= 0 && stableIdx < len(blocks) {
			idx = stableIdx
		}
		blocks[idx].CacheControl = sdk.NewCacheControlEphemeralParam()
		return 1
	}
	placed := 0
	if stableIdx >= 0 && stableIdx < len(blocks)-1 {
		blocks[stableIdx].CacheControl = sdk.NewCacheControlEphemeralParam()
		placed++
	}
	blocks[len(blocks)-1].CacheControl = sdk.NewCacheControlEphemeralParam()
	placed++
	return placed
}

// placeToolBreakpoint puts cache_control on the last non-deferred custom
// tool or the tool search tool (whichever comes last); it reports whether
// it placed one.
func placeToolBreakpoint(ts []sdk.ToolUnionParam) bool {
	for i := len(ts) - 1; i >= 0; i-- {
		switch t := ts[i]; {
		case t.OfTool != nil && !t.OfTool.DeferLoading.Value:
			t.OfTool.CacheControl = sdk.NewCacheControlEphemeralParam()
			return true
		case t.OfToolSearchToolBm25_20251119 != nil:
			t.OfToolSearchToolBm25_20251119.CacheControl = sdk.NewCacheControlEphemeralParam()
			return true
		}
	}
	return false
}

func isSystemReminderText(s string) bool {
	return strings.HasPrefix(s, "<system-reminder>") && strings.HasSuffix(s, "</system-reminder>")
}

// placeMessageBreakpoint puts cache_control on the last persistent block
// (skipping transient <system-reminder> text blocks) of the last message
// that has one, falling back to earlier messages when a trailing message
// contains only transient reminders or non-cacheable blocks; it reports
// whether it placed one.
func placeMessageBreakpoint(msgs []sdk.MessageParam) bool {
	for mi := len(msgs) - 1; mi >= 0; mi-- {
		var bs []sdk.ContentBlockParamUnion
		switch m := msgs[mi]; {
		case m.OfUser != nil:
			bs = m.OfUser.Content
		case m.OfAssistant != nil:
			bs = m.OfAssistant.Content
		}
		for i := len(bs) - 1; i >= 0; i-- {
			cc := sdk.NewCacheControlEphemeralParam()
			switch b := bs[i]; {
			case b.OfText != nil:
				if isSystemReminderText(b.OfText.Text) {
					continue
				}
				b.OfText.CacheControl = cc
			case b.OfToolResult != nil:
				b.OfToolResult.CacheControl = cc
			case b.OfImage != nil:
				b.OfImage.CacheControl = cc
			case b.OfDocument != nil:
				b.OfDocument.CacheControl = cc
			case b.OfToolUse != nil:
				b.OfToolUse.CacheControl = cc
			default:
				continue // thinking, provider blocks: not marked
			}
			return true
		}
	}
	return false
}

// providerBlock replays a recorded server block as it came.
func providerBlock(p llm.Part) (sdk.ContentBlockParamUnion, bool) {
	raw := p.Meta[MetaBlock]
	if raw == "" || !json.Valid([]byte(raw)) {
		return sdk.ContentBlockParamUnion{}, false
	}
	return param.Override[sdk.ContentBlockParamUnion](json.RawMessage(raw)), true
}

// searchParts turns a server_tool_use / tool_search_tool_result block into
// parts: the block to replay, and for a result a summary naming the
// loaded tools.
func searchParts(b sdk.ContentBlockUnion, queries map[string]string) []llm.Part {
	raw, err := json.Marshal(b.ToParam())
	if err != nil {
		return nil
	}
	parts := []llm.Part{{Type: llm.PartProviderBlock, Meta: map[string]string{MetaBlock: string(raw)}}}
	switch b.Type {
	case "server_tool_use":
		var in struct {
			Query   string `json:"query"`
			Pattern string `json:"pattern"`
		}
		_ = json.Unmarshal(b.Input, &in)
		queries[b.ID] = in.Query + in.Pattern
	case "tool_search_tool_result":
		r := b.AsToolSearchToolResult()
		var names []string
		for _, ref := range r.Content.ToolReferences {
			names = append(names, ref.ToolName)
		}
		text := "搜索工具：" + queries[r.ToolUseID]
		if r.Content.ErrorCode != "" {
			text += "（失败：" + string(r.Content.ErrorCode) + "）"
		} else if len(names) > 0 {
			text += " → " + strings.Join(names, ", ")
		}
		parts = append(parts, llm.Part{Type: llm.PartServerTool, Text: text,
			Meta: map[string]string{"kind": llm.ServerToolSearch, "tools": strings.Join(names, ",")}})
	}
	return parts
}
