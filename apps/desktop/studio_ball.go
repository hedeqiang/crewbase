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
}

// Keep the ball attached to the app, including while moving between displays.
// A window flush with the screen edge has no room for an overhang.
func ballLimits(parent mygo.Rectangle) (left, top, right, bottom int) {
	left = parent.X - ballOverhang - ballMargin
	right = parent.X + parent.Width - ballDiameter + ballOverhang - ballMargin
	top = parent.Y + titleBarHeight + 4 - ballMargin
	floor := 20
	if parent.Width < 1140 && parent.Height >= 500 {
		// Leave room for the send button when the composer reaches the window edge.
		floor = 136
	}
	bottom = parent.Y + parent.Height - floor - ballDiameter - ballMargin
	return left, top, max(left, right), max(top, bottom)
}

func (d studioDock) position(parent, display mygo.Rectangle) mygo.Point {
	left, top, right, bottom := ballLimits(parent)
	x := right
	if d.Left {
		x = left
	}
	y := top + int(math.Round(float64(bottom-top)*min(1, max(0, d.Y))))
	if display.Width >= ballWindow && display.Height >= ballWindow {
		x = max(display.X, min(x, display.X+display.Width-ballWindow))
		y = max(display.Y, min(y, display.Y+display.Height-ballWindow))
	}
	return mygo.Point{X: x, Y: y}
}

type ballFace struct {
	X, Y float32
	Shut bool
}

type studioBall struct {
	parent, child                      *mygo.Window
	dock                               studioDock
	face                               *ui.Signal[ballFace]
	save                               func(studioDock)
	open                               func()
	timer                              *time.Timer
	visible, reduced, pressed, dragged bool
	start, origin                      mygo.Point
}

// SetStudioBall is restricted to the trusted workbench. Other clients use the
// in-page control. This is a child window, never a system-wide floating panel.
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
	b.child = mygo.NewWindow(mygo.WindowOptions{
		Parent: parent, Title: "Agent Studio", Width: ballWindow, Height: ballWindow, Hidden: true,
		Frameless: true, Transparent: true, SkipTaskbar: true, DisableResize: true,
		DisableMinimize: true, DisableMaximize: true, DisableShadow: true, DisableFocus: true,
		Content: ui.View(b.draw),
	})
	parent.OnMove(b.place)
	parent.OnResize(b.place)
	parent.OnShow(func() {
		if b.visible {
			b.place()
			b.child.ShowInactive()
		}
	})
	b.child.OnClosed(func() { b.visible = false; b.stopBlink() })
	return b
}

func (b *studioBall) draw() {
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
				if !inside && !b.pressed {
					b.rest()
				}
			}).
			OnPointerMove(func(x, y float32) {
				if b.reduced || b.pressed {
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
	if b.dock.Left {
		x = 4
	}
	b.face.Set(ballFace{X: x})
}

func (b *studioBall) show(visible, reduced bool) {
	b.visible, b.reduced = visible, reduced
	b.pressed = false
	b.stopBlink()
	if !visible {
		b.child.Hide()
		return
	}
	b.place()
	b.child.Update(b.rest)
	if b.parent.IsVisible() && !b.parent.IsMinimized() {
		b.child.ShowInactive()
	}
	if !reduced {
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
		b.child.Update(func() {
			if b.timer != timer || !b.visible || b.reduced {
				return
			}
			if !b.pressed && b.child.IsVisible() {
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
	if !b.visible || b.pressed || b.parent.IsDestroyed() {
		return
	}
	r := b.parent.Bounds()
	at := b.dock.position(r, mygo.Screen.DisplayMatching(r).Bounds)
	b.child.SetPosition(at.X, at.Y)
}

func (b *studioBall) pointer(e ui.PointerEvent) {
	if e.Button != 0 && e.Kind != ui.PointerCancel {
		return
	}
	switch e.Kind {
	case ui.PointerPress:
		b.pressed, b.dragged = true, false
		b.start = mygo.Screen.CursorScreenPoint()
		b.origin.X, b.origin.Y = b.child.Position()
		if !b.reduced {
			b.face.Set(ballFace{Shut: true})
		}
	case ui.PointerMove:
		if !b.pressed {
			return
		}
		now := mygo.Screen.CursorScreenPoint()
		dx, dy := now.X-b.start.X, now.Y-b.start.Y
		if !b.dragged && dx*dx+dy*dy < 25 {
			return
		}
		b.dragged = true
		left, top, right, bottom := ballLimits(b.parent.Bounds())
		b.child.SetPosition(max(left, min(right, b.origin.X+dx)), max(top, min(bottom, b.origin.Y+dy)))
	case ui.PointerRelease, ui.PointerCancel:
		if !b.pressed {
			return
		}
		b.pressed = false
		if e.Kind == ui.PointerRelease && b.dragged {
			x, y := b.child.Position()
			left, top, right, bottom := ballLimits(b.parent.Bounds())
			b.dock = studioDock{Left: x < (left+right)/2, Y: min(1, max(0, float64(y-top)/float64(max(1, bottom-top))))}
			b.save(b.dock)
		}
		b.place()
		b.rest()
		if e.Kind == ui.PointerRelease && !b.dragged {
			b.open()
		}
	}
}
