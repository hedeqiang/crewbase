package notify

import (
	"testing"

	"github.com/hedeqiang/crewbase/kernel"
)

type namedDesktop struct{ rec }

func (*namedDesktop) Name() string { return "desktop" }

func TestPrivateReviewDoesNotFanOut(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	s := NewService()
	remote := &namedDesktop{}
	s.AddChannel(h.Root(), desktop{h: h})
	s.AddChannel(h.Root(), remote)
	local := make(chan string, 3)
	Sent.Listen(h.Root(), func(n Notification) { local <- n.Title })
	private := Notification{DesktopOnly: true, Kind: KindNeedsYou, Title: "private draft", Urgent: true}
	s.Send(t.Context(), private)
	if err := s.SendTo(t.Context(), "desktop", private); err != nil {
		t.Fatal(err)
	}
	if len(local) != 2 || len(remote.got) != 0 {
		t.Fatal("unexpected private notification routing")
	}
	s.Send(t.Context(), Notification{Kind: KindNeedsYou, Title: "normal", Urgent: true})
	if len(local) != 3 || len(remote.got) != 1 || remote.got[0] != "normal" {
		t.Fatal("ordinary approval missing")
	}
}
