package sshwork

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/pkg/sftp"
)

type Request struct {
	Action           string `json:"action"`
	Path             string `json:"path"`
	Content          string `json:"content"`
	Version          string `json:"version"`
	Command          string `json:"command"`
	Timeout          int    `json:"timeout_seconds"`
	old, replacement string
}

type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}
type Response struct {
	Entries []Entry `json:"entries,omitempty"`
	Content string  `json:"content"`
	Version string  `json:"version,omitempty"`
	Code    int     `json:"code"`
}

const maxText = 1 << 20

func (w *workspace) resolve(name string) (string, error) {
	if strings.ContainsRune(name, 0) {
		return "", errors.New("invalid path")
	}
	p := path.Clean(name)
	if !path.IsAbs(p) {
		p = path.Join(w.Dir, p)
	}
	if p != w.Dir && !strings.HasPrefix(p, strings.TrimSuffix(w.Dir, "/")+"/") {
		return "", errors.New("outside SSH workspace")
	}
	return p, nil
}

// Reject symlink components, including a root replaced after connection.
// Never resolve remote file names against the daemon's working directory.
func (w *workspace) check(c *sftp.Client, p string, create bool) error {
	dir := w.Dir
	if p != dir {
		dir = path.Dir(p)
	}
	if create {
		root, err := c.RealPath(w.Dir)
		if err != nil {
			return err
		}
		if root != w.Dir {
			return errors.New("remote root moved")
		}
		cur := w.Dir
		for _, part := range strings.Split(strings.TrimPrefix(dir, w.Dir), "/") {
			if part == "" {
				continue
			}
			cur = path.Join(cur, part)
			fi, err := c.Lstat(cur)
			if os.IsNotExist(err) {
				if err = c.Mkdir(cur); err != nil {
					return err
				}
			} else if err != nil {
				return err
			} else if !fi.IsDir() {
				return errors.New("expected directory, symlinks are not supported")
			}
		}
	}
	real, err := c.RealPath(dir)
	if err != nil {
		return err
	}
	if real != dir {
		return errors.New("symlink outside working directory or directory moved")
	}
	return nil
}

func version(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

func read(c *sftp.Client, p string) (string, error) {
	f, err := c.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxText+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxText || !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return "", errors.New("only UTF-8 text up to 1 MiB is supported")
	}
	return string(b), nil
}

func save(c *sftp.Client, p, text string, fi os.FileInfo) error {
	if len(text) > maxText || strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		return errors.New("only UTF-8 text up to 1 MiB is supported")
	}
	tmp := path.Join(path.Dir(p), ".crewbase-"+rand.Text())
	f, err := c.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = c.Remove(tmp)
		}
	}()
	mode := os.FileMode(0600)
	if fi != nil {
		mode = fi.Mode().Perm()
	}
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write([]byte(text))
	}
	// Flush the temporary file before making it visible on hosts that
	// support fsync. A successful close alone can leave empty data after a crash.
	if _, ok := c.HasExtension("fsync@openssh.com"); ok && err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if fi == nil {
		err = c.Rename(tmp, p)
	} else {
		err = c.PosixRename(tmp, p)
	}
	return err
}

func (w *workspace) file(c *sftp.Client, r Request, agent bool, out *Response) error {
	p, err := w.resolve(r.Path)
	if err != nil {
		return err
	}
	if err = w.check(c, p, r.Action == "write"); err != nil {
		return err
	}
	fi, err := c.Lstat(p)
	if err != nil && !(os.IsNotExist(err) && r.Action == "write") {
		return err
	}
	if r.Action == "list" {
		if !fi.IsDir() {
			return errors.New("not a directory")
		}
		items, err := c.ReadDir(p)
		if err != nil {
			return err
		}
		for _, e := range items {
			if !e.IsDir() && !e.Mode().IsRegular() {
				continue
			}
			out.Entries = append(out.Entries, Entry{e.Name(), e.IsDir(), e.Size()})
		}
		sort.Slice(out.Entries, func(i, j int) bool {
			a, b := out.Entries[i], out.Entries[j]
			if a.Dir != b.Dir {
				return a.Dir
			}
			return a.Name < b.Name
		})
		return nil
	}
	if fi != nil {
		if !fi.Mode().IsRegular() || fi.Size() > maxText {
			return errors.New("expected a regular text file up to 1 MiB")
		}
		text, err := read(c, p)
		if err != nil {
			return err
		}
		v := version(text)
		if r.Action == "read" {
			out.Content, out.Version = text, v
			if agent {
				w.reads[p] = v
			}
			return nil
		}
		if agent {
			r.Version = w.reads[p]
		}
		if r.Version != v {
			return errors.New("remote file changed or has not been read; read it again before saving")
		}
		if r.Action == "edit" {
			if r.old == "" || strings.Count(text, r.old) != 1 {
				return errors.New("old_string must occur exactly once")
			}
			r.Content = strings.Replace(text, r.old, r.replacement, 1)
		}
	} else if r.Version != "" || agent && w.reads[p] != "" {
		return errors.New("remote file was removed")
	}
	if r.Action != "write" && r.Action != "edit" {
		return errors.New("invalid file operation")
	}
	if err = save(c, p, r.Content, fi); err != nil {
		return err
	}
	out.Version = version(r.Content)
	if agent {
		w.reads[p] = out.Version
	}
	return nil
}

// RegularFile checks a deliverable using only metadata. It must not count as
// an agent read or replace the version used for optimistic writes.
func (s *Service) RegularFile(ctx context.Context, agent, session, id, name string) bool {
	w := s.lookup(agent, session, id)
	if w == nil || !fs.ValidPath(name) {
		return false
	}
	p, err := w.resolve(name)
	if err != nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if s.lookup(agent, session, id) != w {
		return false
	}
	var regular bool
	err = w.files(ctx, func(c *sftp.Client) error {
		if err := w.check(c, p, false); err != nil {
			return err
		}
		fi, err := c.Lstat(p)
		regular = err == nil && fi.Mode().IsRegular()
		return err
	})
	return err == nil && regular && s.lookup(agent, session, id) == w
}

func (s *Service) Do(ctx context.Context, agent, session, id string, r Request, fromAgent bool) (Response, error) {
	return s.do(ctx, agent, session, id, s.lookup(agent, session, id), r, fromAgent)
}

func (s *Service) do(ctx context.Context, agent, session, id string, w *workspace, r Request, fromAgent bool) (Response, error) {
	var out Response
	if w == nil {
		return out, errors.New("SSH workspace disconnected; reconnect before continuing")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if s.lookup(agent, session, id) != w {
		return out, errors.New("SSH workspace changed")
	}
	if r.Action == "exec" {
		return w.run(ctx, r)
	}
	err := w.files(ctx, func(c *sftp.Client) error { return w.file(c, r, fromAgent, &out) })
	return out, err
}

func (s *Service) Execute(ctx context.Context, call tools.Call) (tools.Result, error) {
	var opts struct {
		Request
		Offset, Limit int
		Background    bool
		Terminal      string `json:"terminal"`
		WaitMS        int    `json:"wait_ms"`
		Secrets       map[string]string
	}
	if err := call.Decode(&opts); err != nil {
		return tools.Errorf("%v", err), nil
	}
	if err := s.waitForConnection(ctx, call.Agent, call.Session.ID(), call.Remote); err != nil {
		return tools.Errorf("%v", err), nil
	}
	// Pin this dispatch to the workspace checked here. A second lookup
	// after a concurrent reconnect must never redirect an old action.
	w := s.lookup(call.Agent, call.Session.ID(), call.Remote)
	if w == nil {
		return tools.Errorf("SSH workspace disconnected"), nil
	}
	if call.SSHStep.Boot != "" && call.SSHStep.Boot != w.boot {
		return tools.Errorf("SSH host boot changed while waiting. This call was NOT sent. Inspect current committed progress before continuing."), nil
	}
	r := opts.Request
	if step := call.SSHStep; step.NeedsInspection {
		// A documented resume may use the same command. Block blind replay
		// until the model has received new evidence in a separate step.
		if call.Name == "bash" && step.LastLine != "" && strings.TrimSpace(r.Command) == step.LastLine {
			return tools.Errorf("Blocked replay after reboot. Check committed progress before resuming."), nil
		}
		if call.Name == "write_file" || call.Name == "edit_file" || call.Name == "bash" && (opts.Background || opts.Terminal != "" && opts.Terminal != "read") {
			return tools.Errorf("SSH host rebooted. Inspect committed progress first with read_file or a separate, successful read-only status command."), nil
		}
	}
	switch call.Name {
	case "list_dir":
		r.Action = "list"
	case "read_file":
		r.Action = "read"
	case "write_file":
		r.Action = "write"
	case "edit_file":
		r.Action = "edit"
		r.old = call.String("old_string")
		r.replacement = call.String("new_string")
	case "bash":
		if len(opts.Secrets) > 0 {
			return tools.Errorf("SSH does not support vault injection"), nil
		}
		if opts.Background && opts.Terminal == "" {
			opts.Terminal = "line"
		}
		if opts.Terminal != "" {
			return s.interact(ctx, w, call, opts.Terminal, opts.WaitMS)
		}
		r.Action = "exec"
		r.Path = call.String("cwd")
	default:
		return tools.Errorf("unavailable in SSH workspace"), nil
	}
	out, err := s.do(ctx, call.Agent, call.Session.ID(), call.Remote, w, r, true)
	if err != nil {
		return tools.Errorf("SSH: %v", err), nil
	}
	var b output
	switch r.Action {
	case "read":
		first := max(1, opts.Offset)
		limit := opts.Limit
		if limit <= 0 {
			limit = 2000
		}
		for i, line := range strings.Split(out.Content, "\n") {
			if i+1 < first {
				continue
			}
			if i+1-first >= limit || b.truncated {
				b.truncated = true
				break
			}
			fmt.Fprintf(&b, "%d\t%s\n", i+1, line)
		}
	case "list":
		for _, e := range out.Entries {
			name := e.Name
			if e.Dir {
				name += "/"
			}
			fmt.Fprintln(&b, name)
		}
	case "exec":
		if out.Code != 0 {
			if call.SSHStep.NeedsInspection {
				return tools.Errorf("exit %d (progress check failed; run the read-only status command alone, separately from process searches)\n%s", out.Code, out.Content), nil
			}
			return tools.Errorf("exit %d\n%s", out.Code, out.Content), nil
		}
		return tools.Text("exit 0\n" + out.Content), nil
	default:
		return tools.Text("Saved " + r.Path + " on SSH server"), nil
	}
	if b.truncated {
		return tools.Text(b.String() + "\n[truncated]"), nil
	}
	return tools.Text(b.String()), nil
}
