package main

import (
	"github.com/egoist/mygo"
	"testing"
)

func TestStudioBallStaysWithParent(t *testing.T) {
	display := mygo.Rectangle{X: -1600, Y: 25, Width: 1600, Height: 1000}
	parent := mygo.Rectangle{X: -1430, Y: 100, Width: 1160, Height: 740}
	for _, left := range []bool{true, false} {
		dock := studioDock{Left: left, Y: 1}
		at := dock.position(parent, display)
		if at.Y+ballMargin+ballDiameter != parent.Y+parent.Height-20 {
			t.Fatalf("bottom offset %v", at)
		}
		want := parent.X + parent.Width + ballOverhang - ballDiameter
		if left {
			want = parent.X - ballOverhang
		}
		if at.X+ballMargin != want {
			t.Fatalf("edge %v", at)
		}
		moved := parent
		moved.X += 55
		moved.Y += 70
		moved.Height += 30
		next := dock.position(moved, display)
		if next.X-at.X != 55 || next.Y-at.Y != 100 {
			t.Fatalf("lost anchor: %v -> %v", at, next)
		}
		for _, y := range []float64{-1, 0, .25, 1, 2} {
			dock.Y = y
			p := dock.position(display, display)
			if p.X < display.X || p.X+ballWindow > display.X+display.Width || p.Y < display.Y || p.Y+ballWindow > display.Y+display.Height {
				t.Fatalf("offscreen: %v", p)
			}
		}
	}
}
