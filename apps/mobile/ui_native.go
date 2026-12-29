package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/biometrics"
	"github.com/egoist/mygo/plugins/camera"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	mFill    = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	mPage    = s.Of(s.Width(s.Fill), s.Padding(28, 18, 28, 18), s.Gap(14))
	mCard    = s.Of(s.Width(s.Fill), s.Padding(14), s.Gap(10), s.Background(s.Palette.Surface), s.Radius(14))
	mRow     = s.Of(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10))
	mGrow    = s.Grow(1)
	mTitle   = s.Of(s.FontSize(20), s.FontWeight(s.Bold))
	mSecLbl  = s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
	mSub     = s.Of(s.Width(s.Fill), s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.MaxLines(0))
	mErrTxt  = s.Of(s.Width(s.Fill), s.FontSize(13), s.TextColor(s.Palette.Danger), s.MaxLines(0))
	mOkTxt   = s.Of(s.Width(s.Fill), s.FontSize(13), s.TextColor(s.Palette.Accent), s.MaxLines(0))
	mBadgeOn = s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Accent))
)

// Direct connections share the "lan" transport, including Tailscale Serve.
func connectionLabel(h HostProfile) string {
	if h.Mode == "relay" {
		return "端到端加密中继"
	}
	if u, err := url.Parse(h.URL); err == nil && u.Scheme == "https" {
		if strings.HasSuffix(strings.ToLower(u.Hostname()), ".ts.net") {
			return "Tailscale"
		}
		return "HTTPS 直连"
	}
	return "局域网直连"
}

// Key by host ID so reordering or switching hosts preserves the other
// rows, including their keyboard focus and accessibility nodes.
func pairedHostsView(hosts *ui.Signal[[]HostProfile], active *ui.Signal[string], switchTo, remove func(string)) {
	ui.Show(func() bool { return len(hosts.Get()) > 0 }, func() {
		selected := ui.NewSelector(active)
		ui.Text("已配对主机").Style(mSecLbl)
		ui.Column().Style(mCard).Children(func() {
			ui.ForStore(hosts, func(h HostProfile) string { return h.ID }, func(host *ui.Store[HostProfile]) {
				id := host.Peek().ID
				ui.Row().Style(mRow).Children(func() {
					ui.Column().Style(mGrow).Children(func() {
						ui.Text(host.Select(func(h *HostProfile) string { return h.Name })).Style(s.FontWeight(s.Semibold))
						ui.Text(host.Select(func(h *HostProfile) string {
							return connectionLabel(*h) + " · " + h.URL
						})).Style(mSub)
					})
					ui.Show(func() bool { return selected.Is(id) }, func() {
						ui.Text("当前").Style(mBadgeOn)
					}, func() {
						ui.Button("切换").OnClick(func() { switchTo(id) })
					})
					ui.Button("移除").OnClick(func() { remove(id) })
				})
			})
		})
	})
}

// openHostSheet presents the native iOS Host Switcher & QR Pairing sheet
// (UISheetPresentationController on iOS, modal window on desktop preview).
func (a *mobileApp) openHostSheet(startWithScanner bool) {
	mygo.App.WhenReady(func() {
		a.mu.Lock()
		if a.hostSheet != nil {
			a.mu.Unlock()
			return
		}
		parent := a.win
		a.mu.Unlock()
		if parent == nil {
			return
		}

		hosts := ui.NewSignalFunc(a.store.List(), slices.Equal)
		activeID := ""
		if cur, ok := a.store.Active(); ok {
			activeID = cur.ID
		}
		activeSig := ui.NewSignal(activeID)
		bioOn := ui.NewSignal(a.store.BiometricLock())
		pairInput := ui.NewSignal("")
		directName := ui.NewSignal("")
		directURL := ui.NewSignal("")
		directTok := ui.NewSignal("")
		showManual := ui.NewSignal(false)
		busySig := ui.NewSignal(false)
		errSig := ui.NewSignal("")
		okSig := ui.NewSignal("")

		var sheet *mygo.Sheet
		var sheetWin *mygo.Window

		closeSheet := func() {
			a.mu.Lock()
			a.hostSheet = nil
			a.mu.Unlock()
			if sheet != nil {
				sheet.Dismiss()
			} else if sheetWin != nil {
				sheetWin.Close()
			}
		}

		refreshLocal := func() {
			hosts.Set(a.store.List())
			if cur, ok := a.store.Active(); ok {
				activeSig.Set(cur.ID)
			} else {
				activeSig.Set("")
			}
		}

		submitPairLink := func(raw string) {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				errSig.Set("请先扫描二维码或粘贴配对链接")
				return
			}
			busySig.Set(true)
			errSig.Set("")
			okSig.Set("")
			go func() {
				parsed, err := ParsePairInput(raw)
				if err == nil {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					prof, tok, rerr := RedeemPairing(ctx, parsed, defaultDeviceName())
					cancel()
					if rerr != nil {
						err = rerr
					} else {
						_, err = a.store.Upsert(prof, tok)
					}
				}
				sheetWin.Update(func() {
					busySig.Set(false)
					if err != nil {
						mygo.Haptics.Error()
						errSig.Set(err.Error())
						return
					}
					mygo.Haptics.Success()
					pairInput.Set("")
					okSig.Set("配对成功，正在进入工作台…")
					refreshLocal()
					a.applyActiveHost(true)
					closeSheet()
				})
			}()
		}

		submitDirect := func() {
			// Read one submission on the UI thread. The fields can change
			// while the token is being verified.
			name := strings.TrimSpace(directName.Get())
			u := strings.TrimSpace(directURL.Get())
			tok := strings.TrimSpace(directTok.Get())
			if u == "" || tok == "" {
				errSig.Set("请输入主机地址和访问令牌")
				return
			}
			if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				u = "http://" + u
			}
			busySig.Set(true)
			errSig.Set("")
			okSig.Set("")
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				tier, err := VerifyDirectToken(ctx, u, tok)
				cancel()
				if err == nil {
					_, err = a.store.Upsert(HostProfile{
						Name:       name,
						Mode:       "lan",
						URL:        u,
						DeviceName: defaultDeviceName(),
						Tier:       tier,
					}, tok)
				}
				sheetWin.Update(func() {
					busySig.Set(false)
					if err != nil {
						mygo.Haptics.Error()
						errSig.Set(err.Error())
						return
					}
					mygo.Haptics.Success()
					directTok.Set("")
					refreshLocal()
					a.applyActiveHost(true)
					closeSheet()
				})
			}()
		}

		openQRScanner := func() {
			a.presentQRScanner(sheetWin, func(codeText string) {
				pairInput.Set(codeText)
				submitPairLink(codeText)
			}, func(reason string) {
				errSig.Set(reason)
			})
		}

		sheetWin = mygo.NewWindow(mygo.WindowOptions{
			Title:  "Crewbase 主机连接",
			Width:  420,
			Height: 680,
			Hidden: true,
			Content: ui.View(func() {
				ui.Column().Style(mFill).Children(func() {
					ui.ScrollView().KeyboardDismiss().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
						ui.Column().Style(mPage).Children(func() {
							// Header
							ui.Row().Style(mRow).Children(func() {
								ui.Column().Style(mGrow).Children(func() {
									ui.Text("连接 Crewbase 主机").Style(mTitle)
									ui.Text("在电脑上打开「设置 › 主机与设备 › 配对手机」，扫码或粘贴配对链接。").Style(mSub)
								})
								ui.Show(func() bool { return activeSig.Get() != "" }, func() {
									ui.Button("完成").OnClick(closeSheet)
								})
							})

							pairedHostsView(hosts, activeSig, func(id string) {
								if _, ok := a.store.SetActive(id); !ok {
									return
								}
								mygo.Haptics.Selection()
								a.applyActiveHost(true)
								closeSheet()
							}, func(id string) {
								if err := a.store.Remove(id); err != nil {
									errSig.Set(err.Error())
								}
								refreshLocal()
								a.applyActiveHost(true)
							})

							// QR Scan + Paste Pair Link card
							ui.Text("扫码或链接配对").Style(mSecLbl)
							ui.Column().Style(mCard).Children(func() {
								ui.PrimaryButton("打开相机扫描配对二维码").Style(s.Width(s.Fill)).OnClick(openQRScanner)
								ui.TextInput(pairInput).
									Placeholder("粘贴电脑上复制的配对链接").
									Keyboard(ui.KeyboardURL).
									Capitalize(ui.CapitalizeNone).
									Autocorrect(false)
								ui.PrimaryButton(func() string {
									if busySig.Get() {
										return "正在配对连接…"
									}
									return "通过配对链接连接"
								}).Style(s.Width(s.Fill)).OnClick(func() {
									if !busySig.Get() {
										submitPairLink(pairInput.Get())
									}
								})
							})

							// Manual URL + Token fallback
							ui.Row().Style(mRow).Children(func() {
								ui.Text("手动直连（地址 + Token）").Style(mSecLbl)
								ui.Button(func() string {
									if showManual.Get() {
										return "收起"
									}
									return "展开"
								}).OnClick(func() { showManual.Set(!showManual.Get()) })
							})
							ui.Show(showManual.Get, func() {
								ui.Column().Style(mCard).Children(func() {
									ui.TextInput(directName).Placeholder("主机名称（如：公司 Mac）")
									ui.TextInput(directURL).
										Placeholder("主机地址（如：http://192.168.1.10:7788）").
										Keyboard(ui.KeyboardURL).
										Capitalize(ui.CapitalizeNone).
										Autocorrect(false)
									ui.TextInput(directTok).
										Placeholder("访问令牌（~/.crewbase/token）").
										Password(true).
										InputMethod(false).
										Capitalize(ui.CapitalizeNone).
										Autocorrect(false)
									ui.PrimaryButton("验证并保存直连").Style(s.Width(s.Fill)).OnClick(func() {
										if !busySig.Get() {
											submitDirect()
										}
									})
								})
							})

							// Biometrics lock toggle (shown when Face ID / Touch ID is available)
							ui.Show(func() bool { return a.biometricKind() != "" }, func() {
								ui.Text("设备安全").Style(mSecLbl)
								ui.Row().Style(mCard).Children(func() {
									ui.Row().Style(mRow).Children(func() {
										ui.Column().Style(mGrow).Children(func() {
											ui.Text("面容 ID / 触控 ID 应用锁").Style(s.FontWeight(s.Semibold))
											ui.Text("从后台返回 Crewbase 时要求生物识别解锁").Style(mSub)
										})
										ui.Switch(bioOn, "").OnClick(func() {
											want := bioOn.Get()
											go func() {
												if want {
													ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
													err := biometrics.Authenticate(ctx, "开启 Crewbase 生物识别应用锁")
													cancel()
													if err != nil {
														sheetWin.Update(func() {
															bioOn.Set(false)
															errSig.Set("生物识别验证未通过")
														})
														return
													}
												}
												_ = a.store.SetBiometricLock(want)
												a.emitState()
											}()
										})
									})
								})
							})

							ui.Show(func() bool { return errSig.Get() != "" }, func() {
								ui.Text(errSig.Get).Style(mErrTxt)
							})
							ui.Show(func() bool { return okSig.Get() != "" }, func() {
								ui.Text(okSig.Get).Style(mOkTxt)
							})
						})
					})
				})
			}),
		})

		sheetWin.OnClose(func(*mygo.CloseEvent) {
			a.mu.Lock()
			a.hostSheet = nil
			a.mu.Unlock()
		})
		if runtime.GOOS == "ios" || runtime.GOOS == "android" {
			sheet = mygo.PresentSheet(parent, sheetWin, mygo.SheetOptions{
				Detents: []float64{0.85, 1.0},
			})
			a.mu.Lock()
			a.hostSheet = sheet
			a.mu.Unlock()
		} else {
			sheetWin.Show()
		}

		if startWithScanner {
			openQRScanner()
		}
	})
}

// presentQRScanner opens a native full-screen AVCaptureSession QR scanner sheet
// on iOS (CameraX on Android), calling onCode on the first detected Crewbase QR.
func (a *mobileApp) presentQRScanner(parent *mygo.Window, onCode func(string), onErr func(string)) {
	var cam *camera.Camera
	var scanWin *mygo.Window
	var scanSheet *mygo.Sheet
	done := false

	closeScan := func() {
		if cam != nil {
			cam.Destroy()
			cam = nil
		}
		if scanSheet != nil {
			scanSheet.Dismiss()
		} else if scanWin != nil {
			scanWin.Close()
		}
	}

	camSig := ui.NewSignal[*camera.Camera](nil)
	scanWin = mygo.NewWindow(mygo.WindowOptions{
		Title:  "扫描配对二维码",
		Hidden: true,
		Content: ui.View(func() {
			ui.Column().Style(mFill).Children(func() {
				ui.Row().Style(s.Of(s.Direction(s.Horizontal), s.Padding(14, 16), s.Align(s.Center))).Children(func() {
					ui.Text("将桌面端配对二维码放入框内").Style(s.Of(mGrow, s.FontWeight(s.Semibold)))
					ui.Button("取消").OnClick(closeScan)
				})
				ui.Dynamic(func() {
					if c := camSig.Get(); c != nil {
						ui.WebView(c).Style(mFill)
					}
				})
			})
		}),
	})

	c, err := camera.New(scanWin, camera.Options{
		OnCode: func(code camera.Code) {
			if done || strings.TrimSpace(code.Text) == "" {
				return
			}
			done = true
			mygo.Haptics.Success()
			txt := code.Text
			closeScan()
			onCode(txt)
		},
	})
	if err != nil {
		scanWin.Close()
		if errors.Is(err, errors.ErrUnsupported) {
			onErr("当前设备不支持相机扫码，请直接粘贴桌面端配对链接。")
		} else {
			onErr(fmt.Sprintf("打开相机失败：%v", err))
		}
		return
	}
	cam = c
	camSig.Set(c)

	scanWin.OnClose(func(*mygo.CloseEvent) {
		if cam != nil {
			cam.Destroy()
			cam = nil
		}
	})
	if runtime.GOOS == "ios" || runtime.GOOS == "android" {
		scanSheet = mygo.PresentSheet(parent, scanWin, mygo.SheetOptions{Detents: []float64{1.0}})
	} else {
		scanWin.Show()
	}
}
