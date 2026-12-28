package main

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestStudioBallTransparentCanvas(t *testing.T) {
	b := &studioBall{face: ui.NewSignal(ballFace{})}
	view := ui.NewTester(b.draw, ballWindow, ballWindow)
	defer view.Close()
	for _, dark := range []bool{false, true} {
		view.SetDark(dark)
		for _, scale := range []int{1, 2} {
			view.SetScale(float32(scale))
			frame := view.Image()
			n := ballWindow * scale
			for _, x := range []int{0, n - 1} {
				for _, y := range []int{0, n - 1} {
					if px := frame.RGBAAt(x, y); px.A != 0 {
						t.Fatalf("opaque backdrop at (%d,%d), dark=%v scale=%d: %v", x, y, dark, scale, px)
					}
				}
			}
			if px := frame.RGBAAt(n/2, n/2); px.A != 255 || px.R != 0 {
				t.Fatalf("missing black face at scale %d: %v", scale, px)
			}
			for _, x := range []int{24, 39} {
				if px := frame.RGBAAt(x*scale, 29*scale); px.A != 255 || px.R != 255 {
					t.Fatalf("missing white eye at x=%d: %v", x, px)
				}
			}
		}
	}
}

func TestStudioBallClickThrough(t *testing.T) {
	region := ballInputRegion()
	for y := 0; y < ballWindow; y++ {
		for x := 0; x < ballWindow; x++ {
			hit := false
			for _, r := range region {
				if x >= r.X && x < r.X+r.Width && y >= r.Y && y < r.Y+r.Height {
					hit = true
					break
				}
			}
			// Measure from the pixel center, in half-point units.
			dx, dy := 2*x+1-ballWindow, 2*y+1-ballWindow
			if hit != (dx*dx+dy*dy < ballDiameter*ballDiameter) {
				t.Fatalf("wrong hit target at (%d,%d)", x, y)
			}
		}
	}
}

func TestStudioBallFreeDrag(t *testing.T) {
	drag := ballDrag{start: mygo.Point{X: 922, Y: 367}, origin: mygo.Point{X: 900, Y: 350}}
	drag.move(mygo.Point{X: 925, Y: 369})
	if drag.moved {
		t.Fatal("a small tremor should still click")
	}
	display := mygo.Display{ID: 2, WorkArea: mygo.Rectangle{X: -1600, Y: -280, Width: 1600, Height: 1000}}
	at := drag.move(mygo.Point{X: -561, Y: -23})
	if !drag.moved || at != (mygo.Point{X: -583, Y: -40}) {
		t.Fatalf("lost grab offset on the other display: %v", at)
	}
	drag.move(drag.start)
	if !drag.moved {
		t.Fatal("a round trip must not open the studio")
	}
	data, err := json.Marshal(dropBall(at, display))
	if err != nil {
		t.Fatal(err)
	}
	var saved studioDock
	if err := json.Unmarshal(data, &saved); err != nil || saved.DisplayID == nil || *saved.DisplayID != display.ID {
		t.Fatalf("lost display after reload: %s (%v)", data, err)
	}
	for _, mainX := range []int{10, 500} {
		main := mygo.Rectangle{X: mainX, Y: 80, Width: 960, Height: 680}
		if got := saved.position(main, display.WorkArea); got != at {
			t.Fatalf("free placement followed the workbench: %v, want %v", got, at)
		}
	}
}

func TestStudioBallDropWithinWorkArea(t *testing.T) {
	display := mygo.Display{ID: 1, Bounds: mygo.Rectangle{Width: 1440, Height: 900},
		WorkArea: mygo.Rectangle{X: 40, Y: 30, Width: 1400, Height: 800}}
	for _, tc := range []struct{ at, want mygo.Point }{
		{mygo.Point{X: -12, Y: 10}, mygo.Point{X: 40, Y: 30}},
		{mygo.Point{X: 1438, Y: 880}, mygo.Point{X: 1440 - ballWindow, Y: 830 - ballWindow}},
	} {
		dock := dropBall(tc.at, display)
		if got := dock.position(mygo.Rectangle{}, ballWorkArea(display)); got != tc.want {
			t.Fatalf("drop %v: got %v, want %v", tc.at, got, tc.want)
		}
	}
}

func TestStudioBallInitialEdgePlacement(t *testing.T) {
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
