package toolsbasic

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/textutil"
)

// Each read is audited by Registry.Run. Only the outer call appears in
// the assistant message, so raw child results stay out of model history.
func (b *basic) batchTool(reg *tools.Registry, read *tools.Tool) *tools.Tool {
	return &tools.Tool{
		Name: "read_batch", Category: tools.CategoryRead, Load: tools.LoadDeferred, Group: "files", SessionKinds: []string{"agent"},
		Description: "Search local text files for a literal. Split more than 8 paths into separate calls of 1-8 files each. Shows the first match and the final two matches with line numbers per file. The last match is final when the scan is complete. For partial scans continue with read_file at the indicated offset.",
		Params: tools.Schema(map[string]any{
			"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": 8, "description": "Relative workspace paths."},
			"match": tools.Prop("string", "Case-sensitive literal to find in each line."),
		}, "paths", "match"),
		OfferTo: func(id string) bool { t, ok := reg.Get(id, read.Name); return ok && t == read },
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct {
				Paths []string
				Match string
			}
			if call.Session == nil || call.Remote != "" || call.Recheck != nil {
				return tools.Errorf("batch search is only available in a local workspace session"), nil
			}
			if call.Decode(&args) != nil || len(args.Paths) < 1 {
				return tools.Errorf("provide paths as an array of relative file names and match as one literal"), nil
			}
			if len(args.Paths) > 8 {
				return tools.Errorf("received %d paths, split into batches of at most 8 paths", len(args.Paths)), nil
			}
			if strings.TrimSpace(args.Match) == "" || len(args.Match) > 256 || strings.ContainsAny(args.Match, "\x00\n\r") {
				return tools.Errorf("match must be one nonempty literal of at most 256 bytes without line breaks or NUL"), nil
			}
			for _, path := range args.Paths {
				if !filepath.IsLocal(path) || len(path) > 512 || strings.ContainsAny(path, "\x00\r\n") {
					return tools.Errorf("expected relative workspace paths"), nil
				}
			}
			authorized := func() bool {
				tool, ok := reg.Get(call.Agent, read.Name)
				return ok && tool == read && ctx.Err() == nil && !call.Session.Meta().Deleted && (call.CheckAccess == nil || call.CheckAccess())
			}
			var out strings.Builder
			success := 0
			for _, path := range args.Paths {
				if !authorized() {
					return tools.Errorf("batch cancelled or access revoked"), nil
				}
				child := call
				child.ParentID, child.ID, child.Name, child.BatchRead = call.ID, session.NewID("read"), read.Name, read
				child.Mode, child.OwnerConfirmed = agent.ModeReadOnly, false
				child.Roots, child.ReadRoots = nil, nil
				child.Args, _ = json.Marshal(map[string]string{"path": path})
				exe := reg.Run(ctx, b.c, child)
				if exe.RecordError != nil {
					return tools.Errorf("batch read could not be recorded"), nil
				}
				if exe.Denied || exe.Parked || !authorized() {
					return tools.Errorf("batch stopped: read not authorized for %q", path), nil
				}
				fmt.Fprintf(&out, "%q (call %s):\n", path, child.ID)
				if exe.Result.IsError {
					out.WriteString("read failed\n")
					continue
				}
				if matchingLines(&out, exe.Result.Content, args.Match) {
					success++
				}
			}
			return tools.Result{Content: out.String(), IsError: success == 0}, nil
		},
	}
}

// Keep both ends: discarding the last match in an append-only log can
// silently turn an old decision into the current one. Only numbered lines
// from read_file count as evidence. Non-text and partial scans are explicit.
func matchingLines(out *strings.Builder, body, match string) bool {
	var first, penultimate, last string
	count, scanned := 0, 0
	complete := true
	for line := range strings.SplitSeq(body, "\n") {
		if line == "" || line == "(empty file)" {
			continue
		}
		prefix, content, ok := strings.Cut(line, "\t")
		number, err := strconv.Atoi(strings.TrimSpace(prefix))
		if !ok || err != nil || number != scanned+1 {
			complete = false
			break
		}
		scanned = number
		at := strings.Index(content, match)
		if at < 0 {
			continue
		}
		count++
		// A long line must retain the evidence even if it is far from the start.
		if at > 96 {
			pos := at - 64
			for pos < at && content[pos]&0xc0 == 0x80 {
				pos++
			}
			content = "…" + content[pos:]
		}
		sample := textutil.FitRunes(strconv.Itoa(number)+"\t"+content, 240)
		if count == 1 {
			first = sample
		}
		penultimate, last = last, sample
	}
	if scanned == 0 && !complete {
		out.WriteString("not readable as numbered text\n")
		return false
	}
	fmt.Fprintf(out, "%d matches in %d lines", count, scanned)
	if complete {
		out.WriteString(" (complete)\n")
	} else {
		fmt.Fprintf(out, " (partial, continue with read_file offset=%d)\n", scanned+1)
	}
	if count > 0 {
		out.WriteString(first + "\n")
	}
	if count > 3 {
		fmt.Fprintf(out, "… %d earlier matches omitted\n", count-3)
	}
	if count > 2 {
		out.WriteString(penultimate + "\n")
	}
	if count > 1 {
		out.WriteString(last + "\n")
	}
	return true
}
