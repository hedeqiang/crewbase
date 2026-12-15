package session

import (
	"os"
	"path/filepath"
	"testing"
)

// A crash can leave the log ending in a torn line, or in a whole event
// without its '\n'. Opening the session again must cut or finish that tail,
// so later appends start on a line of their own and nothing is lost.
func TestTornTailRepairedOnLoad(t *testing.T) {
	for name, tail := range map[string]func(log string) error{
		"torn line": func(log string) error {
			f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = f.Write([]byte(`{"v":1,"seq":3,"type":"message/us`))
			return err
		},
		"no final newline": func(log string) error {
			b, err := os.ReadFile(log)
			if err != nil {
				return err
			}
			return os.WriteFile(log, b[:len(b)-1], 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			st, _ := NewStore(nil, dir)
			ss, err := st.Create(Meta{Kind: "agent"})
			if err != nil {
				t.Fatal(err)
			}
			id := ss.ID()
			if _, err := ss.Append(TypeUserMessage, "", UserMessage{Text: "one"}); err != nil {
				t.Fatal(err)
			}
			st.Close()
			if err := tail(filepath.Join(dir, id, logName())); err != nil {
				t.Fatal(err)
			}

			st2, _ := NewStore(nil, dir)
			ss2, err := st2.Get(id)
			if err != nil {
				t.Fatalf("get after crash: %v", err)
			}
			if ss2.LastSeq() != 2 {
				t.Fatalf("LastSeq after crash = %d, want 2", ss2.LastSeq())
			}
			for _, text := range []string{"A", "B"} {
				if _, err := ss2.Append(TypeUserMessage, "", UserMessage{Text: text}); err != nil {
					t.Fatal(err)
				}
			}
			st2.Close()

			st3, _ := NewStore(nil, dir)
			ss3, err := st3.Get(id)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			if err := st3.Scan(id, 0, func(Event) bool { return true }); err != nil {
				t.Fatalf("scan: %v", err)
			}
			if evs := ss3.Events(); len(evs) != 4 || ss3.LastSeq() != 4 {
				t.Fatalf("got %d events, LastSeq %d; want 4 and 4", len(evs), ss3.LastSeq())
			}
			st3.Close()
		})
	}
}
