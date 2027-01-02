package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/hedeqiang/crewbase/capabilities/browser"
)

// builtinPreloadJS instruments every page in the built-in browser to collect
// console.error / unhandledrejection / failed fetch / failed XHR diagnostics
// and provide a Shadow-DOM virtual cursor + live status pill when an agent
// operates the tab. Everything lives on non-enumerable symbols so sites cannot
// collide with it.
const builtinPreloadJS = `(() => {
  if (window.__crewbaseDiagHooked) return;
  window.__crewbaseDiagHooked = true;
  const MAX = 40;
  const diag = { console: [], network: [] };
  window.__crewbaseDrainDiag = () => {
    const out = { console: diag.console.slice(), network: diag.network.slice() };
    diag.console.length = 0;
    diag.network.length = 0;
    return out;
  };
  const pushConsole = (level, parts) => {
    try {
      const text = parts.map(p => {
        if (typeof p === 'string') return p;
        if (p && typeof p.stack === 'string') return p.stack;
        try { return JSON.stringify(p); } catch { return String(p); }
      }).join(' ').slice(0, 600);
      if (diag.console.length >= MAX) diag.console.shift();
      diag.console.push({ level, text, url: location.href });
    } catch {}
  };
  const origErr = console.error;
  console.error = function(...args) {
    pushConsole('error', args);
    return origErr.apply(this, args);
  };
  window.addEventListener('error', (e) => {
    pushConsole('error', [e.message || 'Uncaught error', e.filename ? e.filename + ':' + e.lineno : '']);
  });
  window.addEventListener('unhandledrejection', (e) => {
    pushConsole('error', ['UnhandledRejection:', e.reason]);
  });
  const pushNet = (method, url, status, reason) => {
    try {
      if (diag.network.length >= MAX) diag.network.shift();
      diag.network.push({ method: String(method || 'GET'), url: String(url || '').slice(0, 400), status: Number(status) || 0, reason: String(reason || '').slice(0, 200) });
    } catch {}
  };
  if (typeof window.fetch === 'function') {
    const origFetch = window.fetch;
    window.fetch = function(input, init) {
      const url = typeof input === 'string' ? input : (input && input.url) || '';
      const method = (init && init.method) || (input && input.method) || 'GET';
      return origFetch.apply(this, arguments).then((res) => {
        if (res && res.status >= 400) pushNet(method, url, res.status, res.statusText || ('HTTP ' + res.status));
        return res;
      }, (err) => {
        pushNet(method, url, 0, err && err.message ? err.message : 'Network error');
        throw err;
      });
    };
  }
  if (typeof XMLHttpRequest === 'function') {
    const origOpen = XMLHttpRequest.prototype.open;
    const origSend = XMLHttpRequest.prototype.send;
    XMLHttpRequest.prototype.open = function(m, u) {
      this.__cbMethod = m; this.__cbUrl = u;
      return origOpen.apply(this, arguments);
    };
    XMLHttpRequest.prototype.send = function() {
      this.addEventListener('loadend', () => {
        if (this.status === 0 || this.status >= 400) {
          pushNet(this.__cbMethod || 'GET', this.__cbUrl || '', this.status, this.statusText || 'XHR failed');
        }
      });
      return origSend.apply(this, arguments);
    };
  }
  // Shadow-DOM animated virtual cursor & status pill for live agent visibility.
  let host = null, cursorEl = null, pillEl = null, ringEl = null, hideTimer = null;
  const ensureOverlay = () => {
    if (host && host.isConnected) return true;
    if (!document.documentElement) return false;
    host = document.createElement('div');
    host.id = '__crewbase_agent_overlay';
    host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
    const root = host.attachShadow({ mode: 'closed' });
    const st = document.createElement('style');
    st.textContent =
      '.cur{position:fixed;left:0;top:0;width:22px;height:22px;transform:translate(-999px,-999px);transition:transform .24s cubic-bezier(.22,1,.36,1),opacity .2s;opacity:0;filter:drop-shadow(0 2px 4px rgba(0,0,0,.35));}' +
      '.ring{position:fixed;left:0;top:0;width:28px;height:28px;border-radius:999px;border:2px solid #3987e5;background:rgba(57,135,229,.18);transform:translate(-999px,-999px) scale(.6);opacity:0;transition:transform .24s cubic-bezier(.22,1,.36,1),opacity .25s;}' +
      '.pill{position:fixed;left:0;top:0;transform:translate(-999px,-999px);transition:transform .24s cubic-bezier(.22,1,.36,1),opacity .2s;opacity:0;padding:4px 10px;border-radius:999px;background:rgba(20,24,33,.9);color:#fff;font:500 12px/1.3 -apple-system,BlinkMacSystemFont,sans-serif;white-space:nowrap;box-shadow:0 4px 14px rgba(0,0,0,.25);border:1px solid rgba(255,255,255,.14);}' +
      '.dot{display:inline-block;width:6px;height:6px;border-radius:999px;background:#4fa3ff;margin-right:6px;vertical-align:middle;}';
    root.appendChild(st);
    ringEl = document.createElement('div');
    ringEl.className = 'ring';
    cursorEl = document.createElement('div');
    cursorEl.className = 'cur';
    cursorEl.innerHTML = '<svg viewBox="0 0 24 24" width="22" height="22"><path d="M4 2l15 10.5-6.6 1.3-3.2 6.2z" fill="#3987e5" stroke="#fff" stroke-width="1.8" stroke-linejoin="round"/></svg>';
    pillEl = document.createElement('div');
    pillEl.className = 'pill';
    root.appendChild(ringEl);
    root.appendChild(cursorEl);
    root.appendChild(pillEl);
    document.documentElement.appendChild(host);
    return true;
  };
  window.__crewbaseSetOverlay = (label, x, y, showCursor) => {
    if (!ensureOverlay()) return;
    if (hideTimer) { clearTimeout(hideTimer); hideTimer = null; }
    if (!label && !showCursor) {
      cursorEl.style.opacity = '0';
      ringEl.style.opacity = '0';
      pillEl.style.opacity = '0';
      return;
    }
    const cx = typeof x === 'number' && x > 0 ? x : Math.round(innerWidth * 0.5);
    const cy = typeof y === 'number' && y > 0 ? y : Math.round(innerHeight * 0.2);
    if (showCursor) {
      cursorEl.style.transform = 'translate(' + cx + 'px,' + cy + 'px)';
      cursorEl.style.opacity = '1';
      ringEl.style.transform = 'translate(' + (cx - 14) + 'px,' + (cy - 14) + 'px) scale(1)';
      ringEl.style.opacity = '1';
      setTimeout(() => { if (ringEl) ringEl.style.opacity = '0'; }, 380);
    }
    if (label) {
      pillEl.innerHTML = '<span class="dot"></span>' + String(label).replace(/[&<>]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;'}[c]));
      const px = Math.min(Math.max(12, cx + 16), Math.max(12, innerWidth - 240));
      const py = Math.min(Math.max(12, cy + 18), Math.max(12, innerHeight - 44));
      pillEl.style.transform = 'translate(' + px + 'px,' + py + 'px)';
      pillEl.style.opacity = '1';
      hideTimer = setTimeout(() => { if (pillEl) pillEl.style.opacity = '0'; }, 6000);
    }
  };
})();`

// ---- builtinPage: implements browser.Page + browser.VisualPage ----

type builtinPage struct {
	b   *builtinBrowser
	tab *builtinTab
}

func evalJSON(ctx context.Context, pg *mygo.Page, expr string) (json.RawMessage, error) {
	code := "return JSON.stringify(await (async () => (" + expr + "))())"
	res, err := pg.EvalContext(ctx, code)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return json.RawMessage("null"), nil
	}
	switch v := res.(type) {
	case string:
		if v == "" || v == "undefined" {
			return json.RawMessage("null"), nil
		}
		return json.RawMessage(v), nil
	default:
		return json.Marshal(v)
	}
}

func (p *builtinPage) Navigate(ctx context.Context, rawURL string) error {
	done := make(chan struct{})
	p.tab.mu.Lock()
	if p.tab.closed || p.tab.wv == nil {
		p.tab.mu.Unlock()
		return browser.ErrNotRunning
	}
	p.tab.loadDone = done
	p.tab.loading = true
	p.tab.mu.Unlock()
	if err := p.tab.wv.Page().LoadURL(rawURL); err != nil {
		return err
	}
	select {
	case <-done:
		if p.tab.isClosed() {
			return browser.ErrNotRunning
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(15 * time.Second):
		return nil
	}
}

func (p *builtinPage) Back(ctx context.Context) error {
	pg := p.tab.wv.Page()
	if !pg.CanGoBack() {
		return errors.New("there is no previous page")
	}
	pg.GoBack()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(250 * time.Millisecond):
		return nil
	}
}

func (p *builtinPage) Eval(ctx context.Context, expr string, out any) error {
	raw, err := evalJSON(ctx, p.tab.wv.Page(), expr)
	if err != nil || out == nil {
		return err
	}
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	return json.Unmarshal(raw, out)
}

func (p *builtinPage) Click(ctx context.Context, x, y float64) error {
	p.SetAgentStatus(ctx, "", x, y, true)
	expr := fmt.Sprintf(`(() => {
		const el = document.elementFromPoint(%f, %f);
		if (!el) return false;
		const opts = { bubbles: true, cancelable: true, view: window, clientX: %f, clientY: %f, button: 0, buttons: 1 };
		el.dispatchEvent(new PointerEvent('pointerdown', opts));
		el.dispatchEvent(new MouseEvent('mousedown', opts));
		if (typeof el.focus === 'function') try { el.focus(); } catch {}
		el.dispatchEvent(new PointerEvent('pointerup', opts));
		el.dispatchEvent(new MouseEvent('mouseup', opts));
		if (typeof el.click === 'function') el.click();
		else el.dispatchEvent(new MouseEvent('click', opts));
		return true;
	})()`, x, y, x, y)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) Hover(ctx context.Context, x, y float64) error {
	p.SetAgentStatus(ctx, "", x, y, true)
	expr := fmt.Sprintf(`(() => {
		const el = document.elementFromPoint(%f, %f);
		if (!el) return false;
		const opts = { bubbles: true, cancelable: true, view: window, clientX: %f, clientY: %f };
		el.dispatchEvent(new PointerEvent('pointerover', opts));
		el.dispatchEvent(new PointerEvent('pointerenter', opts));
		el.dispatchEvent(new MouseEvent('mouseover', opts));
		el.dispatchEvent(new MouseEvent('mouseenter', opts));
		el.dispatchEvent(new MouseEvent('mousemove', opts));
		return true;
	})()`, x, y, x, y)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) DoubleClick(ctx context.Context, x, y float64) error {
	if err := p.Click(ctx, x, y); err != nil {
		return err
	}
	expr := fmt.Sprintf(`(() => {
		const el = document.elementFromPoint(%f, %f);
		if (!el) return false;
		const opts = { bubbles: true, cancelable: true, view: window, clientX: %f, clientY: %f, detail: 2 };
		el.dispatchEvent(new MouseEvent('dblclick', opts));
		return true;
	})()`, x, y, x, y)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) RightClick(ctx context.Context, x, y float64) error {
	p.SetAgentStatus(ctx, "", x, y, true)
	expr := fmt.Sprintf(`(() => {
		const el = document.elementFromPoint(%f, %f);
		if (!el) return false;
		const opts = { bubbles: true, cancelable: true, view: window, clientX: %f, clientY: %f, button: 2, buttons: 2 };
		el.dispatchEvent(new MouseEvent('mousedown', opts));
		el.dispatchEvent(new MouseEvent('mouseup', opts));
		el.dispatchEvent(new MouseEvent('contextmenu', opts));
		return true;
	})()`, x, y, x, y)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) InsertText(ctx context.Context, text string) error {
	b, _ := json.Marshal(text)
	expr := fmt.Sprintf(`((txt) => {
		const el = document.activeElement;
		if (!el) return false;
		if (el.isContentEditable) {
			document.execCommand('insertText', false, txt);
			return true;
		}
		if (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA') {
			const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
			const desc = Object.getOwnPropertyDescriptor(proto, 'value');
			const cur = el.value || '';
			const hasSel = typeof el.selectionStart === 'number' && typeof el.selectionEnd === 'number';
			const start = hasSel ? el.selectionStart : cur.length;
			const end = hasSel ? el.selectionEnd : cur.length;
			const next = cur.slice(0, start) + txt + cur.slice(end);
			if (desc && desc.set) desc.set.call(el, next);
			else el.value = next;
			if (hasSel && typeof el.setSelectionRange === 'function') {
				const pos = start + txt.length;
				try { el.setSelectionRange(pos, pos); } catch {}
			}
			el.dispatchEvent(new Event('input', { bubbles: true }));
			el.dispatchEvent(new Event('change', { bubbles: true }));
			return true;
		}
		return false;
	})(%s)`, string(b))
	return p.Eval(ctx, expr, nil)
}

func isSpecialKey(k string) bool {
	switch k {
	case "Enter", "Tab", "Backspace", "Delete", "Escape",
		"ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
		"Home", "End", "PageUp", "PageDown":
		return true
	}
	return false
}

func (p *builtinPage) Key(ctx context.Context, key string) error {
	b, _ := json.Marshal(key)
	expr := fmt.Sprintf(`((k) => {
		const el = document.activeElement || document.body;
		if (!el) return false;
		const opts = { key: k, code: k, bubbles: true, cancelable: true };
		el.dispatchEvent(new KeyboardEvent('keydown', opts));
		if (k === 'Enter') {
			el.dispatchEvent(new KeyboardEvent('keypress', opts));
			if (el.form && typeof el.form.requestSubmit === 'function') {
				try { el.form.requestSubmit(); } catch {}
			}
		}
		el.dispatchEvent(new KeyboardEvent('keyup', opts));
		return true;
	})(%s)`, string(b))
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) Scroll(ctx context.Context, x, y, dy float64) error {
	expr := fmt.Sprintf(`(() => {
		const el = (%f > 0 || %f > 0) ? document.elementFromPoint(%f, %f) : null;
		let target = el;
		while (target && target !== document.body && target !== document.documentElement) {
			const st = getComputedStyle(target);
			if ((st.overflowY === 'auto' || st.overflowY === 'scroll') && target.scrollHeight > target.clientHeight) {
				target.scrollBy({ top: %f, behavior: 'smooth' });
				return true;
			}
			target = target.parentElement;
		}
		window.scrollBy({ top: %f, behavior: 'smooth' });
		return true;
	})()`, x, y, x, y, dy, dy)
	return p.Eval(ctx, expr, nil)
}

func (p *builtinPage) Screenshot(_ context.Context) ([]byte, error) {
	return p.tab.wv.CapturePage()
}

func (p *builtinPage) Location(ctx context.Context) (string, string, error) {
	var v []string
	if err := p.Eval(ctx, `[location.href, document.title]`, &v); err == nil && len(v) == 2 {
		return v[0], v[1], nil
	}
	p.tab.mu.Lock()
	defer p.tab.mu.Unlock()
	return p.tab.url, p.tab.title, nil
}

func (p *builtinPage) SetViewport(_ context.Context, width, _ int) error {
	if width >= 320 && width <= 1200 {
		p.b.onUI(func() { p.b.panelWidth.Set(float32(width)) })
	}
	return nil
}

func (p *builtinPage) Diagnostics(ctx context.Context) (browser.Diagnostics, error) {
	var d browser.Diagnostics
	if err := p.Eval(ctx, `window.__crewbaseDrainDiag ? window.__crewbaseDrainDiag() : {}`, &d); err != nil {
		return browser.Diagnostics{}, nil
	}
	return d, nil
}

func (p *builtinPage) SetAgentStatus(ctx context.Context, label string, x, y float64, showCursor bool) {
	if p.tab.agentID != "" && label != "" {
		p.b.mu.Lock()
		changed := p.b.stepLabels[p.tab.agentID] != label
		p.b.stepLabels[p.tab.agentID] = label
		p.b.mu.Unlock()
		if changed {
			p.b.syncActiveUI()
		}
	}
	overlayLabel := label
	if strings.HasPrefix(label, "waiting:") {
		overlayLabel = ""
		showCursor = false
	}
	b, _ := json.Marshal(overlayLabel)
	expr := fmt.Sprintf(`window.__crewbaseSetOverlay && window.__crewbaseSetOverlay(%s, %f, %f, %t)`, string(b), x, y, showCursor)
	_ = p.Eval(ctx, expr, nil)
}

var _ browser.VisualPage = (*builtinPage)(nil)
