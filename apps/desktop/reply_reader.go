package main

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type replyDelta struct {
	Text    string `json:"text"`
	Replace bool   `json:"replace"`
}

type replyReader struct {
	content strings.Builder
	text    *ui.Signal[string]
	done    *ui.Signal[bool]
}

func newReplyReader(initial string, live bool) *replyReader {
	r := &replyReader{text: ui.NewSignal(initial), done: ui.NewSignal(!live)}
	if live {
		r.content.WriteString(initial)
	}
	return r
}

func (r *replyReader) update(change replyDelta) {
	if r.done.Peek() {
		return
	}
	if change.Replace {
		r.content.Reset()
	}
	r.content.WriteString(change.Text)
	r.text.Set(r.content.String())
}

func (r *replyReader) view() {
	open, query, current := ui.NewSignal(false), ui.NewSignal(""), ui.NewSignal(0)
	matches := &ui.TextHighlight{
		Terms: func() []string {
			if !open.Get() || query.Get() == "" {
				return nil
			}
			return []string{query.Get()}
		},
		Current: current.Get,
	}
	root := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
	root.Children(func() {
		bar := ui.FindBar(open, query, matches.Count, current)
		fitFindBar(root, bar)
		ui.Shortcut(ui.Cmd, ui.KeyF, func() {
			open.Set(true)
			bar.Focus()
		})
		ui.Watch(query.Get, func(_, _ string) { current.Set(0) })
		r.document(matches)
	})
}

func (r *replyReader) document(matches *ui.TextHighlight) {
	scroll := ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	if !r.done.Peek() {
		scroll.FollowEnd()
	}
	scroll.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(24, 28)).Children(func() {
			// No file or remote image loader for untrusted model output.
			opts := &markdown.Options{PreserveLineBreaks: true, WrapCode: true}
			if r.done.Peek() {
				markdown.View(r.text.Get, opts).HighlightText(matches)
			} else {
				markdown.Stream(r.text.Get, r.done.Get, opts).HighlightText(matches)
			}
		})
	})
}

// ReadReply receives only the selected reply. Closing its source finishes
// the Markdown stream but keeps the document available for reading.
func (d Desktop) ReadReply(ctx context.Context, initial string, live bool, changes *mygo.Source[replyDelta]) error {
	parent, err := d.workspaceParent(ctx)
	if err != nil {
		return err
	}
	reader := newReplyReader(initial, live)
	closed := make(chan struct{})
	var win *mygo.Window
	mygo.RunOnMain(func() {
		if parent.IsDestroyed() || ctx.Err() != nil || d.s.quitting.Load() {
			return
		}
		win = mygo.NewWindow(mygo.WindowOptions{
			Title: tr("replyReader"), Parent: parent, Width: 700, Height: 760, MinWidth: 320, MinHeight: 240,
			Content: ui.View(reader.view),
		})
		win.OnClosed(func() { close(closed); changes.Close() })
	})
	if win == nil {
		return context.Canceled
	}
	for delta, err := range changes.Values() {
		if err != nil {
			if errors.Is(err, mygo.ErrSourceClosed) {
				return nil
			}
			win.Destroy()
			return err
		}
		win.Update(func() { reader.update(delta) })
	}
	if live {
		win.Update(func() { reader.done.Set(true) })
	}
	select {
	case <-closed:
		return nil
	case <-ctx.Done():
		win.Destroy()
		return ctx.Err()
	}
}
