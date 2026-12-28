package main

import (
	"context"
	"math"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var studioOpenEvent = mygo.NewEvent[bool]("crewbase:studio-open")

const (
	ballDiameter = 52
	ballMargin   = 6 // space for the soft shadow
	ballWindow   = ballDiameter + 2*ballMargin
	ballOverhang = 10
)

type studioDock struct {
	Left bool
	Y    float64
	// Older preferences and the initial placement have no DisplayID.
	// A drag switches to coordinates relative to the display's work area.
	DisplayID *int64  `json:",omitempty"`
	X         float64 `json:",omitempty"`
}

func ballWorkArea(display mygo.Display) mygo.Rectangle {
	if display.WorkArea.Width < ballWindow || display.WorkArea.Height < ballWindow {
		return display.Bounds
	}
	return display.WorkArea
}

func dropBall(at mygo.Point, display mygo.Display) studioDock {
	area := ballWorkArea(display)
	fraction := func(offset, span int) float64 {
		return min(1, max(0, float64(offset)/float64(max(1, span-ballWindow))))
	}
	return studioDock{
		DisplayID: &display.ID,
		X:         fraction(at.X-area.X, area.Width),
		Y:         fraction(at.Y-area.Y, area.Height),
	}
}

func (d studioDock) position(parent, area mygo.Rectangle) mygo.Point {
	axis := func(start, length int, fraction float64) int {
		return start + int(math.Round(float64(max(0, length-ballWindow))*min(1, max(0, fraction))))
	}
	if d.DisplayID != nil {
		return mygo.Point{X: axis(area.X, area.Width, d.X), Y: axis(area.Y, area.Height, d.Y)}
	}

	// Until the first drag, sit on the workbench edge, clear of the composer.
	x := parent.X + parent.Width - ballDiameter + ballOverhang - ballMargin
	if d.Left {
		x = parent.X - ballOverhang - ballMargin
	}
	top := parent.Y + titleBarHeight + 4 - ballMargin
	floor := 20
	if parent.Width < 1140 && parent.Height >= 500 {
		floor = 136
	}
	bottom := parent.Y + parent.Height - floor - ballDiameter - ballMargin
	y := top + int(math.Round(float64(max(0, bottom-top))*min(1, max(0, d.Y))))
	if area.Width >= ballWindow && area.Height >= ballWindow {
		x = max(area.X, min(x, area.X+area.Width-ballWindow))
		y = max(area.Y, min(y, area.Y+area.Height-ballWindow))
	}
	return mygo.Point{X: x, Y: y}
}

// Only the disk takes clicks. Its transparent corners and soft shadow let
// presses through to the desktop or whatever window is underneath.
func ballInputRegion() []mygo.Rectangle {
	const radius = ballDiameter / 2
	region := make([]mygo.Rectangle, 0, ballDiameter)
	for y := 0; y < ballDiameter; y++ {
		dy := float64(y) + .5 - radius
		half := int(math.Round(math.Sqrt(radius*radius - dy*dy)))
		region = append(region, mygo.Rectangle{X: ballWindow/2 - half, Y: ballMargin + y, Width: 2 * half, Height: 1})
	}
	return region
}

type ballFace struct {
	X, Y float32
	Shut bool
}

type ballDrag struct {
	start, origin mygo.Point
	moved         bool
}

// Keep the grab point under the cursor, including across display boundaries.
// Once a drag starts, returning to the press position must not open the studio.
func (d *ballDrag) move(cursor mygo.Point) mygo.Point {
	dx, dy := cursor.X-d.start.X, cursor.Y-d.start.Y
	d.moved = d.moved || dx*dx+dy*dy >= 25
	return mygo.Point{X: d.origin.X + dx, Y: d.origin.Y + dy}
}

type studioBall struct {
	parent, panel    *mygo.Window
	dock             studioDock
	face             *ui.Signal[ballFace]
	save             func(studioDock)
	open             func()
	timer            *time.Timer
	visible, reduced bool
	drag             *ballDrag
}

// Only the trusted workbench can show the desktop panel.
func (d Desktop) SetStudioBall(ctx context.Context, visible, reduced bool) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	parent, err := d.workspaceParent(ctx)
	if err != nil {
		return false
	}
	ok := false
	mygo.RunOnMain(func() {
		if parent.IsDestroyed() || d.s.quitting.Load() {
			return
		}
		if visible && d.s.ball == nil {
			prefs := d.s.prefs
			dock := studioDock{Y: 1}
			prefs.mu.Lock()
			if prefs.StudioDock != nil {
				dock = *prefs.StudioDock
			}
			prefs.mu.Unlock()
			d.s.ball = newStudioBall(parent, dock, func(at studioDock) {
				prefs.change(func() { prefs.StudioDock = &at })
			}, func() {
				d.s.showWindow()
				if page := d.s.mainPage(); page != nil {
					_ = studioOpenEvent.EmitPage(page, true)
				}
			})
		}
		if b := d.s.ball; b != nil {
			b.show(visible, reduced)
		}
		ok = true
	})
	return ok
}

func newStudioBall(parent *mygo.Window, dock studioDock, save func(studioDock), open func()) *studioBall {
	b := &studioBall{parent: parent, dock: dock, save: save, open: open, face: ui.NewSignal(ballFace{})}
	b.panel = mygo.NewWindow(mygo.WindowOptions{
		Panel: true, Title: "Agent Studio", Width: ballWindow, Height: ballWindow, Hidden: true,
		Frameless: true, Transparent: true, DisableResize: true,
		DisableShadow: true, DisableFocus: true,
		Content: ui.View(b.draw),
	})
	b.panel.SetInputRegion(ballInputRegion())
	follow := func() {
		if b.dock.DisplayID == nil {
			b.place()
		}
	}
	parent.OnMove(follow)
	parent.OnResize(follow)
	parent.OnShow(b.reveal)
	parent.OnClosed(b.panel.Destroy)
	off := mygo.Screen.OnDisplaysChanged(b.place)
	b.panel.OnClosed(func() {
		off()
		b.visible = false
		b.stopBlink()
	})
	return b
}

func (b *studioBall) draw() {
	// Transparent clears the native window, but MyGo's root also paints a
	// theme background unless the view explicitly opts out.
	ui.Current().Root().Style(s.Background(s.Transparent))
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Row().Style(
			s.Width(ballDiameter), s.Height(ballDiameter), s.Radius(ballDiameter/2),
			s.Background(s.RGB(0, 0, 0)), s.Cursor(s.CursorPointer),
			s.Shadow(s.BoxShadow{Y: 1, Blur: 5, Color: s.RGBA(0, 0, 0, .28)}),
			s.Align(s.Center), s.Gap(8),
			s.PaddingLeft(func() float32 { return 15 + b.face.Get().X }),
			s.PaddingBottom(func() float32 { return 6 - 2*b.face.Get().Y }),
		).Role(ui.RoleButton).Label("Agent Studio").OnPointer(b.pointer).
			OnHover(func(inside bool) {
				if !inside && b.drag == nil {
					b.rest()
				}
			}).
			OnPointerMove(func(x, y float32) {
				if b.reduced || b.drag != nil {
					return
				}
				b.face.Set(ballFace{X: (x - 26) / 5, Y: (y - 26) / 7})
			}).Children(func() {
			for range 2 {
				ui.Box().Style(s.Width(7), s.Radius(4), s.Background(s.RGB(255, 255, 255)),
					s.Height(func() float32 {
						if b.face.Get().Shut {
							return 3
						}
						return 14
					}))
			}
		})
	})
}

func (b *studioBall) rest() {
	x := float32(-4)
	if b.dock.Left || b.dock.DisplayID != nil && b.dock.X < .5 {
		x = 4
	}
	b.face.Set(ballFace{X: x})
}

func (b *studioBall) show(visible, reduced bool) {
	b.visible, b.reduced = visible, reduced
	b.drag = nil
	b.stopBlink()
	if !visible {
		b.panel.Hide()
		return
	}
	// A login launch stays hidden until the workbench is shown the first time.
	if b.parent.IsVisible() || b.panel.IsVisible() {
		b.reveal()
	}
}

func (b *studioBall) reveal() {
	if !b.visible || b.drag != nil {
		return
	}
	b.place()
	b.panel.Update(b.rest)
	b.panel.ShowInactive()
	if !b.reduced && b.timer == nil {
		b.blink(false)
	}
}

func (b *studioBall) stopBlink() {
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
}

func (b *studioBall) blink(closed bool) {
	delay := 5500 * time.Millisecond
	if closed {
		delay = 135 * time.Millisecond
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		b.panel.Update(func() {
			if b.timer != timer || !b.visible || b.reduced {
				return
			}
			if b.drag == nil && b.panel.IsVisible() {
				face := b.face.Peek()
				face.Shut = !closed
				b.face.Set(face)
			}
			b.blink(!closed)
		})
	})
	b.timer = timer
}

func (b *studioBall) place() {
	if !b.visible || b.drag != nil || b.parent.IsDestroyed() {
		return
	}
	r := b.parent.Bounds()
	display := mygo.Screen.DisplayMatching(r)
	if id := b.dock.DisplayID; id != nil {
		for _, candidate := range mygo.Screen.Displays() {
			if candidate.ID == *id {
				display = candidate
				break
			}
		}
	}
	at := b.dock.position(r, ballWorkArea(display))
	b.panel.SetPosition(at.X, at.Y)
}

func (b *studioBall) pointer(e ui.PointerEvent) {
	if e.Button != 0 && e.Kind != ui.PointerCancel {
		return
	}
	switch e.Kind {
	case ui.PointerPress:
		b.drag = &ballDrag{start: mygo.Screen.CursorScreenPoint()}
		b.drag.origin.X, b.drag.origin.Y = b.panel.Position()
		if !b.reduced {
			b.face.Set(ballFace{Shut: true})
		}
	case ui.PointerMove:
		if b.drag == nil {
			return
		}
		at := b.drag.move(mygo.Screen.CursorScreenPoint())
		if b.drag.moved {
			b.panel.SetPosition(at.X, at.Y)
		}
	case ui.PointerRelease, ui.PointerCancel:
		drag := b.drag
		if drag == nil {
			return
		}
		b.drag = nil
		if e.Kind == ui.PointerRelease {
			now := mygo.Screen.CursorScreenPoint()
			at := drag.move(now)
			if drag.moved {
				b.dock = dropBall(at, mygo.Screen.DisplayNearestPoint(now))
				b.save(b.dock)
			}
		}
		b.place()
		b.rest()
		if e.Kind == ui.PointerRelease && !drag.moved {
			b.open()
		}
	}
}
