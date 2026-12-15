package scope

import (
	"fmt"
	"testing"

	"github.com/hedeqiang/crewbase/kernel"
)

func BenchmarkVisible(b *testing.B) {
	h := kernel.NewHost(nil)
	b.Cleanup(h.Close)
	r := New[int](nil)
	for i := range 200 {
		r.Register(h.Root(), fmt.Sprint(i), i)
	}
	a := h.Root().Fork("agent")
	for i := range 40 {
		r.Register(a, fmt.Sprint(180+i), i)
	}
	r.Restrict(a, func(name string) bool { return name != "17" })
	for _, id := range []string{"global", "agent"} {
		b.Run(id, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				r.Visible(id)
			}
		})
	}
}

func BenchmarkLookup(b *testing.B) {
	h := kernel.NewHost(nil)
	b.Cleanup(h.Close)
	r := New[int](nil)
	for i := range 200 {
		r.Register(h.Root(), fmt.Sprint(i), i)
	}
	a := h.Root().Fork("agent")
	r.Register(a, "199", 201)
	for _, name := range []string{"1", "199", "missing"} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				r.Get("agent", name)
			}
		})
	}
}
