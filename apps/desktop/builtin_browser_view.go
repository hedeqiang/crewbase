package main

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ---- Native GPU Side-Panel UI (mygo/ui) ----

const (
	defaultBrowserWidth = 520
	minAppPaneWidth     = 480
	// Split honors both minima even if they overflow. Leave room for its
	// one-point divider so the rightmost controls stay inside the window.
	minBrowserWidth = minWindowWidth - minAppPaneWidth - 1
)

// Keep the main WebView mounted when the side panel opens or closes. Defer
// building the browser controls until the first open, then let Split hide
// them and its divider together without discarding the user's layout.
func (b *builtinBrowser) workspaceView(appPane func()) {
	mounted := false
	ui.Split(b.panelWidth, appPane, func() {
		ui.Show(func() bool { return mounted || b.panelOpen.Get() }, func() {
			mounted = true
			b.sideBrowserView()
		})
	}).
		Second().
		LimitsFunc(func(room float32) ui.SplitLimits {
			// A tiled window or a scaled desktop can give the content less
			// than the requested minimum. Keep the browser toolbar reachable.
			return ui.SplitLimits{FirstMin: max(0, min(minAppPaneWidth, room-1-minBrowserWidth)), SecondMin: minBrowserWidth}
		}).
		Reset(defaultBrowserWidth).
		Collapsed(func() bool { return !b.panelOpen.Get() }).
		Style(style.Width(style.Fill), style.Height(style.Fill))
}

func (b *builtinBrowser) sideBrowserView() {
	ui.Column().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(cbSurface),
	).Children(func() {
		b.tabStripView()
		b.toolbarView()
		b.oauthHintBannerView()
		b.webViewStageView()
		b.statusStripView()
	})
}

// 1. Native Tab Strip — exact 44px height aligning seamlessly with
// Crewbase's 44px conversation header (.chead), keeping clear of
// Windows/Linux top-right window controls when present.
func (b *builtinBrowser) tabStripView() {
	tbSig := ui.Current().TitleBar()
	ui.Row().Style(
		style.Width(style.Fill),
		style.Height(titleBarHeight),
		style.Padding(0, 10),
		style.PaddingRight(func() float32 { return 10 + tbSig.Get().Right }),
		style.Gap(4),
		style.Align(style.Center),
		style.Background(cbPageBg),
		style.BorderWidth(0, 0, 1, 0),
		style.BorderColor(cbBorder),
	).Children(func() {
		// Tabs + new-tab button inside a flex container so many tabs never
		// push the right-side collapse button off-screen.
		ui.Row().Style(
			style.Grow(1),
			style.MinWidth(0),
			style.Height(titleBarHeight),
			style.Gap(4),
			style.Align(style.Center),
			style.Overflow(style.ClipX),
		).Children(func() {
			selected := ui.NewSelector(b.activeID)
			ui.For(b.tabsSig, func(t *builtinTab) string { return t.id }, func(tab *builtinTab) {
				id := tab.id
				b.tabItemView(tab, func() bool { return selected.Is(id) })
			})
			ghostIconButton(icoPlus, 14, "新建标签页", func() {
				go func() { _ = b.OpenUserTab("about:blank") }()
			})
			ui.Spacer().DragWindow()
		})
		ghostIconButton(icoPanelClose, 15, "收起内置浏览器", func() {
			b.setPanelOpenOnUI(false)
		})
	})
}

func (b *builtinBrowser) tabItemView(tab *builtinTab, isAct func() bool) {
	id := tab.id
	ui.Row().Style(
		style.Height(28),
		style.MinWidth(76),
		// Keep the other tabs in place when a page changes title.
		style.Basis(200),
		style.Shrink(1),
		style.Padding(0, 6, 0, 10),
		style.Gap(6),
		style.Align(style.Center),
		style.Radius(8),
		style.Cursor(style.CursorPointer),
		style.BorderWidth(1),
		style.Background(func() style.Color {
			if isAct() {
				return cbTabActiveBg
			}
			return style.Transparent
		}),
		style.BorderColor(func() style.Color {
			if isAct() {
				return cbBorder
			}
			return style.Transparent
		}),
		style.Shadow(func() style.BoxShadow {
			if isAct() {
				return cbTabShadow
			}
			return style.BoxShadow{}
		}),
		style.Hover(style.Background(cbHover)),
	).OnClick(func() {
		b.activateTab(id)
	}).Children(func() {
		ui.DynamicOn(tab.busy.Get, func(loading bool) {
			if loading {
				ui.Spinner().Style(style.Width(12), style.Height(12))
			} else if tab.owner == "agent" {
				dotColor := func() style.Color {
					switch tab.mode.Get() {
					case "takeover":
						return cbOk
					case "waiting":
						return cbAmber
					default:
						return cbAccent
					}
				}
				ui.Box().Style(
					style.Width(7),
					style.Height(7),
					style.Radius(4),
					style.NoShrink(true),
					style.Background(dotColor),
				)
			} else {
				ui.Icon(icoGlobe).Style(style.Width(13), style.Height(13), style.NoShrink(true), style.TextColor(cbMuted))
			}
		})
		ui.Text(&tab.caption).Style(
			style.Basis(0),
			style.Grow(1),
			style.FontSize(12),
			// Keep text metrics stable when switching tabs. Selection
			// changes paint only, without reshaping every clipped title.
			style.FontWeight(style.Medium),
			style.TextColor(func() style.Color {
				if isAct() {
					return cbText
				}
				return cbText2
			}),
			style.SingleLine(true),
			style.Ellipsis("…"),
			style.MinWidth(0),
			style.Shrink(1),
		).TooltipTruncated().
			TooltipPlacement(ui.Placement{Side: ui.SideBottom, Align: style.Start, Offset: 4})
		ui.ButtonBase().
			Label("关闭标签页").
			Style(
				style.Width(18),
				style.Height(18),
				style.HitSlop(4, 2),
				style.Radius(5),
				style.NoShrink(true),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Background(style.Transparent),
				style.TextColor(cbMuted),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(cbHover), style.TextColor(cbText)),
			).
			OnClick(func() {
				b.closeTabByUser(id)
			}).
			Children(func() {
				ui.Icon(icoClose).Style(style.Width(11), style.Height(11))
			})
	})
}

// 2. Navigation & URL Bar — borderless ghost icons + Safari/Arc capsule field.
func (b *builtinBrowser) toolbarView() {
	ui.Row().Style(
		style.Width(style.Fill),
		style.Height(40),
		style.Padding(0, 10),
		style.Gap(4),
		style.Align(style.Center),
		style.Background(cbSurface),
		style.BorderWidth(0, 0, 1, 0),
		style.BorderColor(cbBorder),
	).Children(func() {
		ghostIconButton(icoBack, 15, "后退", func() {
			if t := b.activeTab(); t != nil {
				t.wv.Page().GoBack()
			}
		})
		ghostIconButton(icoForward, 15, "前进", func() {
			if t := b.activeTab(); t != nil {
				t.wv.Page().GoForward()
			}
		})
		ghostIconButton(icoReload, 13.5, "刷新页面", func() {
			if t := b.activeTab(); t != nil {
				t.wv.Page().Reload()
			}
		})

		b.urlBarView()

		// Send current page context & screenshot to chat composer
		ui.ButtonBase().
			Label("引用到对话").
			Tooltip("将当前页面上下文与截图引用到对话").
			Style(
				style.Height(28),
				style.Padding(0, 10),
				style.Gap(5),
				style.Radius(8),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Background(cbAccentSoft),
				style.TextColor(cbAccentText),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(cbAccentSoftHover)),
			).
			OnClick(func() {
				b.sendActivePageToChat()
			}).
			Children(func() {
				ui.Icon(icoSendChat).Style(style.Width(13), style.Height(13))
				ui.Text("引用").Style(style.FontSize(12), style.FontWeight(style.Medium), style.SingleLine(true))
			})

		ghostIconButton(icoExternal, 14, "在系统浏览器中打开", func() {
			if t := b.activeTab(); t != nil {
				if u := t.wv.Page().URL(); strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
					go mygo.Shell.OpenExternal(u)
				}
			}
		})
		ghostIconButton(icoDevTools, 14, "开发者工具", func() {
			if t := b.activeTab(); t != nil {
				t.wv.Page().ToggleDevTools()
			}
		})
	})
}

func (b *builtinBrowser) urlBarView() {
	// Sleek capsule URL input
	ui.Row().Style(
		style.Grow(1),
		style.MinWidth(0),
		style.Height(28),
		style.Padding(0, 10),
		style.Gap(6),
		style.Align(style.Center),
		style.Radius(8),
		style.Overflow(style.Clip),
		style.Background(cbFieldBg),
		style.BorderWidth(1),
		style.BorderColor(style.Transparent),
		style.FocusWithin(
			style.Background(cbSurface),
			style.BorderColor(cbAccent),
		),
	).Children(func() {
		ui.Icon(func() *ui.SVG {
			if strings.HasPrefix(b.urlText.Get(), "https://") {
				return icoLock
			}
			return icoGlobe
		}).Style(style.Width(12), style.Height(12), style.NoShrink(true), style.TextColor(cbMuted))
		ui.TextInputBase(b.urlText).
			Placeholder("输入网址…").
			OnSubmit(func() {
				raw := strings.TrimSpace(b.urlText.Get())
				if raw == "" {
					return
				}
				if !strings.Contains(raw, "://") {
					raw = "https://" + raw
				}
				if t := b.activeTab(); t != nil {
					_ = t.wv.Page().LoadURL(raw)
				} else {
					go func() { _ = b.OpenUserTab(raw) }()
				}
			}).
			Style(
				style.Grow(1),
				style.MinWidth(0),
				style.FontSize(12),
				style.LineHeight(1.25),
				style.TextColor(cbText),
				style.PlaceholderColor(cbMuted),
				style.Background(style.Transparent),
				style.BorderWidth(0),
				style.Padding(0),
			)
	})
}

// 2.5 OAuth WebView-block notice banner (shown automatically when Google
// Sign-In is detected in WKWebView and Chrome is installed on this Mac/PC).
func (b *builtinBrowser) oauthHintBannerView() {
	ui.Dynamic(func() {
		hint := b.oauthHint.Get()
		if hint == "" || !b.chromeAvailable() {
			return
		}
		ui.Row().Style(
			style.Width(style.Fill),
			style.Height(36),
			style.Padding(0, 10),
			style.Gap(8),
			style.Align(style.Center),
			style.Background(cbAmberBg),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(cbAmberBorder),
		).Children(func() {
			ui.Box().Style(
				style.Width(7),
				style.Height(7),
				style.Radius(4),
				style.NoShrink(true),
				style.Background(cbAmber),
			)
			ui.Text(hint).Style(
				style.Grow(1),
				style.MinWidth(0),
				style.FontSize(12),
				style.FontWeight(style.Medium),
				style.TextColor(cbAmberText),
				style.SingleLine(true),
				style.Ellipsis("…"),
			)
			ui.ButtonBase().
				Label("用 Chrome 登录").
				Tooltip("一键切换到真实 Chrome 窗口继续登录，完成后自动交还给 Agent").
				Style(
					style.Height(24),
					style.Padding(0, 10),
					style.Gap(4),
					style.Radius(6),
					style.NoShrink(true),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Background(cbAccent),
					style.TextColor(style.Hex("#FFFFFF")),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(cbAccentHover)),
				).
				OnClick(func() {
					go b.triggerChromeHandoff()
				}).
				Children(func() {
					ui.Icon(icoExternal).Style(style.Width(12), style.Height(12))
					ui.Text("用 Chrome 登录").Style(style.FontSize(11.5), style.FontWeight(style.Medium), style.SingleLine(true))
				})
			ghostIconButton(icoClose, 12, "关闭提示", func() {
				b.oauthHint.Set("")
			})
		})
	})
}

// 3. Active Native 60fps WebView
func (b *builtinBrowser) webViewStageView() {
	ui.Box().Style(style.Width(style.Fill), style.Grow(1), style.Background(cbSurface)).Children(func() {
		ui.Dynamic(func() {
			if wv := b.activeWV.Get(); wv != nil {
				ui.WebView(wv).Style(style.Width(style.Fill), style.Height(style.Fill))
			} else {
				b.emptyStateView()
			}
		})
	})
}

func (b *builtinBrowser) emptyStateView() {
	ui.Column().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Gap(10),
		style.Padding(24),
	).Children(func() {
		ui.Box().Style(
			style.Width(44),
			style.Height(44),
			style.Radius(12),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Background(cbPageBg),
			style.BorderWidth(1),
			style.BorderColor(cbBorder),
		).Children(func() {
			ui.Icon(icoGlobe).Style(style.Width(20), style.Height(20), style.TextColor(cbMuted))
		})
		ui.Text("Crewbase 内置浏览器").Style(style.FontSize(14), style.FontWeight(style.Semibold), style.TextColor(cbText))
		ui.Text("输入网址直接浏览，或让 Agent 在这里实时操作页面").Style(style.FontSize(12), style.TextColor(cbMuted))
	})
}

// 4. Live Agent / Waiting / Takeover Status Strip — refined light/dark
// native surface matching Crewbase's palette (never a harsh dark slab).
func (b *builtinBrowser) statusStripView() {
	ui.DynamicOn(b.bannerMode.Get, func(mode string) {
		if mode == "" {
			return
		}
		var bg, border, dot, txt style.Color
		switch mode {
		case "waiting":
			bg, border, dot, txt = cbAmberBg, cbAmberBorder, cbAmber, cbAmberText
		case "takeover":
			bg, border, dot, txt = cbOkBg, cbOkBorder, cbOk, cbOkText
		default:
			bg, border, dot, txt = cbPageBg, cbBorder, cbAccent, cbText2
		}
		ui.Row().Style(
			style.Width(style.Fill),
			style.Height(40),
			style.Padding(0, 12),
			style.Gap(8),
			style.Align(style.Center),
			style.Background(bg),
			style.BorderWidth(1, 0, 0, 0),
			style.BorderColor(border),
		).Children(func() {
			ui.Box().Style(
				style.Width(8),
				style.Height(8),
				style.Radius(4),
				style.NoShrink(true),
				style.Background(dot),
			)
			// Keep the controls mounted. Replacing just the text node
			// reuses cached layouts when switching back to a tab.
			ui.Dynamic(func() {
				ui.Text(b.bannerText.Get()).Style(
					style.Grow(1),
					style.MinWidth(0),
					style.FontSize(12),
					style.FontWeight(style.Medium),
					style.TextColor(txt),
					style.SingleLine(true),
					style.Ellipsis("…"),
				)
			})
			if (mode == "waiting" || mode == "takeover") && b.chromeAvailable() {
				ui.ButtonBase().
					Label("用 Chrome 登录").
					Tooltip("切换到真实 Chrome 窗口继续（完整支持 Google / 第三方 OAuth 登录）").
					Style(
						style.Height(26),
						style.Padding(0, 9),
						style.Gap(4),
						style.Radius(7),
						style.NoShrink(true),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Background(cbSurface),
						style.TextColor(cbText),
						style.BorderWidth(1),
						style.BorderColor(cbBorder),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(cbHover)),
					).
					OnClick(func() {
						go b.triggerChromeHandoff()
					}).
					Children(func() {
						ui.Icon(icoExternal).Style(style.Width(12), style.Height(12))
						ui.Text("Chrome 登录").Style(style.FontSize(11.5), style.FontWeight(style.Medium), style.SingleLine(true))
					})
			}
			label, icon, size := "停止并接管", icoHand, float32(13)
			fill, hover, text := cbDangerSoft, cbDangerSoftHover, cbDangerText
			padding := float32(10)
			switch mode {
			case "waiting":
				label, padding = "接管浏览器", 11
				fill, hover, text = cbAccent, cbAccentHover, style.Hex("#FFFFFF")
			case "takeover":
				label, padding = "还给 Agent", 11
				icon, size = icoPlay, 12
				fill, hover, text = cbOk, cbOkHover, style.Hex("#FFFFFF")
			}
			ui.ButtonBase().
				Label(label).
				Style(
					style.Height(26),
					style.Padding(0, padding),
					style.Gap(5),
					style.Radius(7),
					style.NoShrink(true),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Background(fill),
					style.TextColor(text),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(hover)),
				).
				OnClick(func() {
					// Same-mode tab switches reuse this button.
					ag := b.bannerAg.Peek()
					if ag == "" {
						return
					}
					if mode == "takeover" {
						go b.Handback(ag)
					} else {
						go b.Takeover(ag, "desktop")
					}
				}).
				Children(func() {
					ui.Icon(icon).Style(style.Width(size), style.Height(size))
					ui.Text(label).Style(style.FontSize(12), style.FontWeight(style.Medium), style.SingleLine(true))
				})
		})
	})
}
