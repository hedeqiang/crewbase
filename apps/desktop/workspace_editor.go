package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// Workspace tools are available only to the main, trusted workbench, never
// to pages opened in the side browser or a remote machine's window.
func (d Desktop) workspaceParent(ctx context.Context) (*mygo.Window, error) {
	parent := mygo.CallerWindow(ctx)
	if parent == nil || parent != d.s.window() || mygo.CallerPage(ctx) != d.s.mainPage() || parent.IsDestroyed() || d.s.quitting.Load() {
		return nil, errors.New("workspace window unavailable")
	}
	return parent, nil
}

type workspaceDocument struct {
	Path     string `json:"path"`
	Text     string `json:"text"`
	Mode     string `json:"mode"`
	Original string `json:"original,omitempty"`
}

func (doc workspaceDocument) buffer(text string) *editor.Buffer {
	b := editor.NewBuffer(text)
	b.SetLanguage(editor.LanguageFor(doc.Path))
	return b
}

func (doc workspaceDocument) markdown() bool {
	switch strings.ToLower(path.Ext(doc.Path)) {
	case ".md", ".markdown", ".mdown", ".mkd":
		return true
	}
	return false
}

// Use WriteTo rather than String for the result: the editor normalizes
// line endings for its display but retains the original ending of each line.
func documentText(b *editor.Buffer) string {
	// Len counts each newline once. Allow one extra byte for each
	// potential CRLF so writing a large document needs no buffer growth.
	size := b.Len()
	if b.MixedLineEndings() || b.LineEnding() == "\r\n" {
		size += b.LineCount() - 1
	}
	var out strings.Builder
	out.Grow(size)
	_, _ = b.WriteTo(&out)
	return out.String()
}

func (doc workspaceDocument) view(buf *editor.Buffer, apply, cancel func()) {
	md := doc.markdown()
	st := &editor.State{Buffer: buf, Indent: editor.IndentDetect, BracketColors: true, SoftWrap: md}
	preview := ui.NewSignal(md)
	ui.Shortcut(ui.Cmd, ui.KeyS, apply)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Text(path.Base(doc.Path)).Style(s.Grow(1), s.MinWidth(0), s.FontWeight(s.Medium), s.Overflow(s.ClipX))
			if doc.Mode == "compare" {
				ui.Text(tr("compareSides")).Style(s.TextColor(s.Palette.TextMuted))
			} else if md {
				ui.Button(func() string {
					if preview.Get() {
						return tr("hidePreview")
					}
					return tr("showPreview")
				}).OnClick(func() { preview.Set(!preview.Peek()) })
			} else {
				ui.Text(func() string {
					p := st.CursorPos()
					return fmt.Sprintf("%d · %d", p.Line+1, p.Col+1)
				}).Style(s.TextColor(s.Palette.TextMuted))
			}
			ui.Button(tr("cancelEdit")).OnClick(cancel)
			ui.PrimaryButton(tr("doc." + doc.Mode)).OnClick(apply)
		})
		if doc.Mode == "compare" {
			diff := &editor.DiffState{Old: doc.buffer(doc.Original), New: buf, Editable: true, BracketColors: true, Wrap: true}
			editor.DiffView(diff).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			return
		}
		source := func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				editor.View(st).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Focus()
				if !md && buf.LineCount() >= 150 {
					editor.Minimap(st).Style(s.Width(80), s.Height(s.Fill))
				}
			})
		}
		if !md {
			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(source)
			return
		}
		ui.Split(ui.NewSignal[float32](460), source, func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Padding(18), s.Width(s.Fill)).Children(func() {
					// Subscribe to edits only while visible. Coalesce bursts in
					// large files before flattening the rope for Markdown.
					rendered := ui.NewSignal("")
					ui.Watch(preview.Get, func(visible, _ bool) {
						if !visible {
							return
						}
						first := true
						ui.Watch(st.Version, func(_, _ uint64) {
							render := func() { rendered.Set(buf.String()) }
							if first || buf.Len() < 64<<10 {
								first = false
								render()
								return
							}
							ui.OnCleanup(ui.Current().After(90*time.Millisecond, render))
						})
					})
					// No image loader: project files cannot request local or remote URLs.
					markdown.View(rendered.Get, &markdown.Options{WrapCode: true})
				})
			})
		}).Second().Collapsed(func() bool { return !preview.Get() }).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	})
}

// EditDocument edits an in-memory copy. Only the caller can save it through
// the existing local or version-checked SSH API. A nil result means cancel.
func (d Desktop) EditDocument(ctx context.Context, doc workspaceDocument) (*string, error) {
	parent, err := d.workspaceParent(ctx)
	if err != nil {
		return nil, err
	}
	if doc.Path == "" || (doc.Mode != "save" && doc.Mode != "draft" && doc.Mode != "compare") {
		return nil, errors.New("invalid document")
	}
	buf := doc.buffer(doc.Text)
	var win *mygo.Window
	var accepted bool
	closed := make(chan struct{})
	mygo.RunOnMain(func() {
		if parent.IsDestroyed() || ctx.Err() != nil || d.s.documentWindow != nil || d.s.quitting.Load() {
			return
		}
		win = mygo.NewWindow(mygo.WindowOptions{
			Parent: parent, Modal: true, Title: path.Base(doc.Path), Width: 1000, Height: 680, MinWidth: 540, MinHeight: 320,
			Content: ui.View(func() {
				doc.view(buf, func() { accepted = true; win.Close() }, func() { win.Close() })
			}),
		})
		win.OnClose(func(e *mygo.CloseEvent) {
			if e.Quitting || accepted || !buf.Modified() {
				return
			}
			r, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: win, Message: tr("discardEdit"), Buttons: []string{tr("keepEdit"), tr("discard")}, DestructiveButtons: []int{1}})
			if err != nil || r.Button != 1 {
				e.PreventDefault()
			}
		})
		d.s.documentWindow = win
		win.OnClosed(func() {
			d.s.documentWindow = nil
			close(closed)
		})
	})
	if win == nil {
		return nil, context.Canceled
	}
	select {
	case <-ctx.Done():
		win.Destroy()
		return nil, ctx.Err()
	case <-closed:
		if !accepted {
			return nil, nil
		}
		text := documentText(buf)
		return &text, nil
	}
}
