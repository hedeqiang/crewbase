package tools

import "slices"

// Never repeat deliveries, delegate or inherit a blanket write grant when
// supplementing evidence. Even an exact match still needs a fresh approval.
func restrictRecheck(d *Decision) {
	c := d.Call
	switch c.Name {
	case "read_file", "grep_search", "list_dir", "glob_files", "history_search", "history_read":
		if d.Category == CategoryRead {
			return
		}
	case "bash":
		var p struct {
			Command, Terminal string
			Background        bool
		}
		if c.Decode(&p) == nil && !p.Background && p.Terminal == "" && p.Command != "" && slices.Contains(c.Recheck, "test:"+p.Command) {
			d.RequireApproval("Review the exact command before checking this result.")
			d.HumanRequired, d.Rememberable = true, false
			return
		}
	case "write_file", "edit_file":
		if p := c.String("path"); p != "" && slices.Contains(c.Recheck, "file:"+p) {
			d.RequireApproval("Confirm a write to the missing deliverable.")
			d.HumanRequired, d.Rememberable = true, false
			return
		}
	}
	d.DenyWith("This follow-up is limited to the missing acceptance checks. Do not repeat earlier actions.")
}
