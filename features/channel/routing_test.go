package channel_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
)

func TestChannelRouting(t *testing.T) {
	svc, reg := setup(t)
	var members []string
	for _, spec := range []agent.Spec{
		{ID: "owner", Name: "Owner"}, {ID: "kai", Name: "Kai"}, {ID: "lan", Name: "阿岚"},
		{ID: "review-a", Name: "审计"}, {ID: "review-b", Name: "审计"}, {ID: "other", Name: "Kai"},
	} {
		a, err := reg.Create(spec)
		if err != nil {
			t.Fatal(err)
		}
		a.Pause()
		members = append(members, a.ID())
	}
	ch, err := svc.Create("routing", members, "", "desktop")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/routing.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text      string
		Targets   []string
		Ambiguous bool
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Text, func(t *testing.T) {
			ss, _ := reg.Sessions().Get(ch.ID)
			before := ss.LastSeq()
			res, err := svc.Post(ch.ID, tc.Text, "lin")
			if tc.Ambiguous {
				if err == nil || ss.LastSeq() != before {
					t.Fatalf("ambiguous request should not dispatch: %+v %v", res, err)
				}
				return
			}
			got := res.Agents
			if len(got) == 0 {
				got = []string{res.Agent}
			}
			if err != nil || !slices.Equal(got, tc.Targets) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.Targets)
			}
		})
	}
}
