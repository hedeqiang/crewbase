package main

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

type workspaceFileRequest struct {
	Agent  string `json:"agent"`
	Path   string `json:"path"`
	Action string `json:"action"`
	Editor string `json:"editor"`
}

// The renderer supplies only an agent and a relative path. Resolve the root
// using the local daemon, including when attached to an existing crewd.
func (d *daemon) workspaceFile(ctx context.Context, agent, path string) (root, file string, err error) {
	if d == nil || agent == "" || agent == "." || agent == ".." || strings.ContainsAny(agent, "/\\") {
		return "", "", errors.New("invalid workspace")
	}
	rel, err := filepath.Localize(path)
	if err != nil || rel == "." {
		return "", "", errors.New("invalid workspace path")
	}
	var view struct {
		Workspace string `json:"workspace"`
	}
	if err := d.getJSON(ctx, "/api/agents/"+url.PathEscape(agent), &view); err != nil {
		return "", "", err
	}
	if !filepath.IsAbs(view.Workspace) {
		return "", "", errors.New("workspace unavailable")
	}
	root, err = filepath.EvalSymlinks(view.Workspace)
	if err != nil {
		return "", "", err
	}
	file, err = filepath.EvalSymlinks(filepath.Join(root, rel))
	if err != nil {
		return "", "", err
	}
	if sub, err := filepath.Rel(root, file); err != nil || sub == "." || !filepath.IsLocal(sub) {
		return "", "", errors.New("path is outside the workspace")
	}
	return root, file, nil
}

func (d Desktop) WorkspaceFileAction(ctx context.Context, req workspaceFileRequest) error {
	parent, err := d.workspaceParent(ctx)
	if err != nil {
		return err
	}
	root, file, err := d.s.daemon().workspaceFile(ctx, req.Agent, req.Path)
	if err != nil {
		return err
	}
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return errors.New("unsupported file type")
	}
	switch req.Action {
	case "reveal":
		if info.IsDir() {
			// Reveal application bundles without launching them.
			if runtime.GOOS == "darwin" {
				if strings.EqualFold(filepath.Ext(file), ".app") {
					return mygo.Shell.RevealItem(file)
				}
				return exec.Command("/usr/bin/open", "-a", "Finder", file).Run()
			}
			return mygo.Shell.OpenPath(file)
		}
		return mygo.Shell.RevealItem(file)
	case "open":
		for _, editor := range workspaceEditors() {
			if editor.ID == req.Editor && (!info.IsDir() || editor.Folders) {
				if runtime.GOOS == "darwin" {
					return exec.Command("/usr/bin/open", "-a", editor.executable, file).Run()
				}
				cmd := exec.Command(editor.executable, file)
				if err := cmd.Start(); err != nil {
					return err
				}
				go cmd.Wait()
				return nil
			}
		}
		return errors.New("editor unavailable")
	case "save":
		if info.IsDir() {
			return errors.New("cannot save a folder as a file")
		}
		// Open before displaying the sheet: a background edit or symlink
		// swap while the sheet is open must not redirect the copy.
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		src, err := os.OpenInRoot(root, rel)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := saveDestination(parent, filepath.Base(req.Path))
		if err != nil || dst == "" {
			return err
		}
		return copyWorkspaceFile(src, dst)
	default:
		return errors.New("unknown file action")
	}
}

func saveDestination(parent *mygo.Window, name string) (string, error) {
	dir, _ := mygo.App.Path(mygo.PathDownloads)
	return mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent: parent, DefaultPath: filepath.Join(dir, name), CreateDirectories: true,
	})
}

// SSH paths belong to the remote host. The existing SSH reader supplies the
// text and the system save panel is the only source of a local destination.
func (d Desktop) SaveRemoteText(ctx context.Context, name, text string) error {
	parent, err := d.workspaceParent(ctx)
	if err != nil {
		return err
	}
	if name == "." || !filepath.IsLocal(name) || filepath.Base(name) != name || len(text) > 1<<20 {
		return errors.New("invalid remote document")
	}
	dst, err := saveDestination(parent, name)
	if err != nil || dst == "" {
		return err
	}
	return atomicfile.WriteFile(dst, []byte(text), 0600)
}

// Stream binary and large files without sending their contents through JS.
// A cancelled or failed copy must leave any existing destination intact.
func copyWorkspaceFile(src *os.File, dst string) error {
	from, err := src.Stat()
	if err != nil {
		return err
	}
	if to, err := os.Stat(dst); err == nil && os.SameFile(from, to) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".crewbase-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, src)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), dst)
}

type workspaceEditor struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Folders    bool   `json:"folders"`
	executable string
}

func (d Desktop) WorkspaceEditors(ctx context.Context) ([]workspaceEditor, error) {
	if _, err := d.workspaceParent(ctx); err != nil {
		return nil, err
	}
	return workspaceEditors(), nil
}

// Only offer known, installed editors. Neither executable names nor command
// lines come from the webview, and file names are always a single argument.
func workspaceEditors() []workspaceEditor {
	home, _ := os.UserHomeDir()
	editors := []workspaceEditor{}
	for _, app := range []struct {
		id, name, mac, windows string
		folders                bool
	}{
		{"code", "VS Code", "Visual Studio Code", "Microsoft VS Code/Code.exe", true},
		{"cursor", "Cursor", "Cursor", "Cursor/Cursor.exe", true},
		{"zed", "Zed", "Zed", "Zed/Zed.exe", true},
		{"antigravity", "Antigravity", "Antigravity IDE", "Antigravity/Antigravity.exe", true},
		{"subl", "Sublime Text", "Sublime Text", "Sublime Text/sublime_text.exe", true},
		{"textedit", "TextEdit", "TextEdit", "", false},
		{"notepad", "Notepad", "", "Notepad.exe", false},
	} {
		var executable string
		var candidates []string
		switch runtime.GOOS {
		case "darwin":
			if app.mac == "" {
				continue
			}
			for _, dir := range []string{"/Applications", filepath.Join(home, "Applications"), "/System/Applications"} {
				candidates = append(candidates, filepath.Join(dir, app.mac+".app"))
			}
		case "windows":
			if app.windows == "" {
				continue
			}
			for _, dir := range []string{os.Getenv("ProgramFiles"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs"), filepath.Join(os.Getenv("SystemRoot"), "System32")} {
				candidates = append(candidates, filepath.Join(dir, app.windows))
			}
		default:
			if app.folders {
				executable, _ = exec.LookPath(app.id)
			}
		}
		for _, path := range candidates {
			if fi, err := os.Stat(path); filepath.IsAbs(path) && err == nil && fi.IsDir() == (runtime.GOOS == "darwin") {
				executable = path
				break
			}
		}
		if filepath.IsAbs(executable) {
			editors = append(editors, workspaceEditor{ID: app.id, Name: app.name, Folders: app.folders, executable: executable})
		}
	}
	return editors
}
