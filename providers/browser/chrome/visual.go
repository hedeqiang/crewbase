package chrome

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/hedeqiang/crewbase/capabilities/browser"
)

// Hover moves the mouse to (x, y) without clicking (browser.VisualPage).
func (p *cdpPage) Hover(ctx context.Context, x, y float64) error {
	return p.do(ctx, chromedp.MouseEvent(chromedp.MouseMoved, x, y))
}

// DoubleClick double-clicks at (x, y) (browser.VisualPage).
func (p *cdpPage) DoubleClick(ctx context.Context, x, y float64) error {
	return p.do(ctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		for _, typ := range []input.DispatchMouseEventType{
			input.DispatchMouseEventTypeMouseMoved,
			input.DispatchMouseEventTypeMousePressed,
			input.DispatchMouseEventTypeMouseReleased,
			input.DispatchMouseEventTypeMousePressed,
			input.DispatchMouseEventTypeMouseReleased,
		} {
			clickCount := int64(1)
			if typ == input.DispatchMouseEventTypeMouseMoved {
				clickCount = 0
			}
			_, err := cdp.Call(ctx, t, input.DispatchMouseEvent, input.DispatchMouseEventParams{
				Type:       typ,
				X:          x,
				Y:          y,
				Button:     input.MouseButtonLeft,
				ClickCount: clickCount,
			})
			if err != nil {
				return err
			}
		}
		return nil
	}))
}

// RightClick context-clicks at (x, y) (browser.VisualPage).
func (p *cdpPage) RightClick(ctx context.Context, x, y float64) error {
	return p.do(ctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		for _, typ := range []input.DispatchMouseEventType{
			input.DispatchMouseEventTypeMouseMoved,
			input.DispatchMouseEventTypeMousePressed,
			input.DispatchMouseEventTypeMouseReleased,
		} {
			_, err := cdp.Call(ctx, t, input.DispatchMouseEvent, input.DispatchMouseEventParams{
				Type:       typ,
				X:          x,
				Y:          y,
				Button:     input.MouseButtonRight,
				ClickCount: 1,
			})
			if err != nil {
				return err
			}
		}
		return nil
	}))
}

// SetViewport resizes the Chrome viewport (browser.VisualPage).
func (p *cdpPage) SetViewport(ctx context.Context, width, height int) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	return p.do(ctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width:  int64(width),
			Height: int64(height),
		})
		return err
	}))
}

// Diagnostics drains console/network diagnostics collected in-page (browser.VisualPage).
func (p *cdpPage) Diagnostics(ctx context.Context) (browser.Diagnostics, error) {
	var d browser.Diagnostics
	_ = p.Eval(ctx, `window.__crewbaseDrainDiag ? window.__crewbaseDrainDiag() : {}`, &d)
	return d, nil
}

// SetAgentStatus renders a subtle virtual cursor / step pill inside Chrome
// pages when visible or streamed via Screencast (browser.VisualPage).
func (p *cdpPage) SetAgentStatus(ctx context.Context, label string, x, y float64, showCursor bool) {
	b, _ := json.Marshal(label)
	expr := fmt.Sprintf(`window.__crewbaseSetOverlay && window.__crewbaseSetOverlay(%s, %f, %f, %t)`, string(b), x, y, showCursor)
	_ = p.Eval(ctx, expr, nil)
}

// SubscribeScreencast implements browser.Screencaster using Chrome CDP
// Page.startScreencast to push live JPEG frames at ~15-30fps over WebSocket
// instead of 2fps HTTP PNG polling.
func (c *Chrome) SubscribeScreencast(ctx context.Context, agentID string) (<-chan browser.ScreencastFrame, error) {
	in := c.peek(agentID)
	if !in.alive() {
		return nil, browser.ErrNotRunning
	}
	lctx, lcancel := context.WithCancel(in.tabCtx)
	stopParent := context.AfterFunc(ctx, lcancel)
	out := make(chan browser.ScreencastFrame, 4)
	var seq atomic.Uint64

	go func() {
		defer close(out)
		defer stopParent()
		defer lcancel()
		_ = chromedp.Listen(lctx, func(ev any) {
			f, ok := ev.(*page.EventScreencastFrame)
			if !ok {
				return
			}
			go func(sid int64) {
				_ = chromedp.Do(in.tabCtx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
					_, err := cdp.Call(ctx, t, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: sid})
					return err
				}))
			}(f.SessionID)
			if len(f.Data) == 0 {
				return
			}
			u, title, _ := in.page.Location(ctx)
			w, h := 0, 0
			if f.Metadata != nil {
				w = int(f.Metadata.DeviceWidth)
				h = int(f.Metadata.DeviceHeight)
			}
			frame := browser.ScreencastFrame{
				Data:   append([]byte(nil), f.Data...),
				Mime:   "image/jpeg",
				Width:  w,
				Height: h,
				URL:    u,
				Title:  title,
				Seq:    seq.Add(1),
			}
			select {
			case out <- frame:
			default: // drop stale frame if consumer is slow; never block CDP
			}
		})
		if in.alive() {
			_ = chromedp.Do(in.tabCtx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
				_, err := cdp.Call(ctx, t, page.StopScreencast, cdp.Empty{})
				return err
			}))
		}
	}()

	q := int64(72)
	err := in.page.do(ctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, page.StartScreencast, page.StartScreencastParams{
			Format:        page.StartScreencastFormatJpeg,
			Quality:       &q,
			MaxWidth:      1280,
			MaxHeight:     900,
			EveryNthFrame: 1,
		})
		return err
	}))
	if err != nil {
		lcancel()
		return nil, err
	}
	return out, nil
}

var _ browser.VisualPage = (*cdpPage)(nil)
var _ browser.Screencaster = (*Chrome)(nil)
