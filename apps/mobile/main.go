// Command mobile is the native iOS / Android client for Crewbase built with MyGo
// (github.com/egoist/mygo): a thin native shell with Keychain credential storage,
// QR code pairing, multi-host switching, Face ID / Touch ID lock, haptics, native
// share sheet, and an embedded local Go proxy serving apps/web/dist over LAN or
// end-to-end encrypted relayd tunnels.
//
//	go tool mygo dev -platform ios apps/mobile
//	go tool mygo build -platform ios/simulator apps/mobile
//	go tool mygo build -platform ios apps/mobile
package main

import (
	"context"
	"log/slog"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/biometrics"
	_ "github.com/egoist/mygo/locales/zh-Hans"
)

const (
	mobileAppName    = "Crewbase"
	mobileDevVersion = "0.9.50"
)

type mobileApp struct {
	store *HostStore
	proxy *LocalProxy

	mu          sync.Mutex
	win         *mygo.Window
	hostSheet   *mygo.Sheet
	online      bool
	metered     bool
	latencyMs   int64
	bioKind     string
	suspendedAt time.Time
	lastNotifID string
	lastURL     string
	lastURLAt   time.Time
	unlocking   atomic.Bool
}

func main() {
	if mygo.App.Version() == "" {
		mygo.App.SetName(mobileAppName)
		mygo.App.SetVersion(mobileDevVersion)
	}
	mygo.App.SetLanguages("zh-Hans", "en")

	store, err := newHostStore("", nil)
	if err != nil {
		slog.Error("mobile: open host store", "err", err)
		os.Exit(1)
	}
	proxy, err := startLocalProxy(store, nil)
	if err != nil {
		slog.Error("mobile: start local proxy", "err", err)
		os.Exit(1)
	}
	defer proxy.Close()

	a := &mobileApp{
		store:  store,
		proxy:  proxy,
		online: true,
	}
	mygo.Bind(Mobile{a})

	// Handle deep links: crewbase://pair?url=...&code=... or https://relay/#/pair?...
	mygo.App.OnOpenURL(func(rawURL string) {
		a.handleIncomingURL(rawURL)
	})

	// Track background suspend/resume for auto-reconnect and optional Face ID lock.
	mygo.Power.OnSuspend(func() {
		a.mu.Lock()
		a.suspendedAt = time.Now()
		a.mu.Unlock()
	})
	mygo.Power.OnResume(func() {
		a.onResumeFromBackground()
	})
	mygo.App.OnActivate(func(bool) {
		a.onResumeFromBackground()
	})

	// Track network transitions (Wi-Fi <-> 5G / offline -> online) to heal Relay tunnels.
	mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
		a.mu.Lock()
		wasOffline := !a.online
		a.online = st.Online
		a.metered = st.Metered
		a.mu.Unlock()
		if st.Online && wasOffline {
			a.proxy.ResetRelay()
			go a.probeAndEmit()
		} else {
			a.emitState()
		}
	})

	mygo.App.WhenReady(func() {
		// Detect Face ID / Touch ID availability off the UI thread.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if kind, err := biometrics.Available(ctx); err == nil && kind != biometrics.None {
				a.mu.Lock()
				a.bioKind = string(kind)
				a.mu.Unlock()
				a.emitState()
			}
		}()

		origin := a.proxy.Origin()
		startURL := origin + "/"
		if _, hasHost := a.store.Active(); hasHost {
			startURL = origin + "/?token=" + url.QueryEscape(proxyTokenSentinel)
		}

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:  mobileAppName,
			Width:  414,
			Height: 844,
			URL:    startURL,
			Page: mygo.PageOptions{
				TrustedOrigins:       []string{origin},
				PreloadScript:        preloadScript(origin, mygo.App.Version()),
				BackgroundThrottling: mygo.ThrottlingOff,
				SwipeNavigation:      true,
			},
		})
		a.mu.Lock()
		a.win = win
		a.mu.Unlock()
		win.Show()

		go a.probeAndEmit()
		go a.pollApprovalsLoop()

		// Support crewbase://pair?... passed as a launch argument (CLI / Xcode / simctl).
		launchedWithPair := false
		for _, arg := range os.Args[1:] {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(arg)), "crewbase://") {
				launchedWithPair = true
				a.handleIncomingURL(arg)
				break
			}
		}

		// First launch with no paired host: open native Host Onboarding sheet automatically.
		if !launchedWithPair {
			if _, hasHost := a.store.Active(); !hasHost {
				a.openHostSheet(false)
			} else if a.store.BiometricLock() {
				go a.enforceBiometricUnlock()
			}
		}
	})

	if err := mygo.App.Run(); err != nil {
		slog.Error("mobile: app run failed", "err", err)
		os.Exit(1)
	}
}

func (a *mobileApp) biometricKind() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.bioKind
}

func (a *mobileApp) snapshotState() MobileState {
	a.mu.Lock()
	online, metered, latency, bioKind := a.online, a.metered, a.latencyMs, a.bioKind
	a.mu.Unlock()
	var active *HostProfile
	if h, ok := a.store.Active(); ok {
		cp := h
		active = &cp
	}
	return MobileState{
		Connected:          active != nil,
		Online:             online,
		Metered:            metered,
		ActiveHost:         active,
		Hosts:              a.store.List(),
		BiometricLock:      a.store.BiometricLock(),
		BiometricAvailable: bioKind,
		LatencyMs:          latency,
		Platform:           runtime.GOOS,
		Version:            mygo.App.Version(),
	}
}

func (a *mobileApp) emitState() {
	a.mu.Lock()
	win := a.win
	a.mu.Unlock()
	if win == nil {
		return
	}
	mobileStateEvent.Emit(win, a.snapshotState())
}

func (a *mobileApp) probeAndEmit() {
	if _, ok := a.store.Active(); !ok {
		a.emitState()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	ok, ms, _, _ := a.proxy.ProbeActive(ctx)
	if ok {
		a.mu.Lock()
		a.latencyMs = ms
		a.mu.Unlock()
	}
	a.emitState()
}

func (a *mobileApp) applyActiveHost(reloadPage bool) {
	a.proxy.ResetRelay()
	go a.probeAndEmit()
	if !reloadPage {
		return
	}
	mygo.App.WhenReady(func() {
		a.mu.Lock()
		win := a.win
		a.mu.Unlock()
		if win == nil || win.Page() == nil {
			return
		}
		origin := a.proxy.Origin()
		if _, ok := a.store.Active(); ok {
			win.Page().LoadURL(origin + "/?token=" + url.QueryEscape(proxyTokenSentinel))
		} else {
			win.Page().LoadURL(origin + "/")
		}
	})
}

func (a *mobileApp) handleIncomingURL(rawURL string) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return
	}
	a.mu.Lock()
	if rawURL == a.lastURL && time.Since(a.lastURLAt) < 10*time.Second {
		a.mu.Unlock()
		return
	}
	a.lastURL = rawURL
	a.lastURLAt = time.Now()
	a.mu.Unlock()
	parsed, err := ParsePairInput(rawURL)
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		prof, tok, err := RedeemPairing(ctx, parsed, defaultDeviceName())
		if err != nil {
			mygo.Haptics.Error()
			a.openHostSheet(false)
			return
		}
		if _, err := a.store.Upsert(prof, tok); err == nil {
			mygo.Haptics.Success()
			a.dismissHostSheet()
			a.applyActiveHost(true)
		}
	}()
}

func (a *mobileApp) dismissHostSheet() {
	a.mu.Lock()
	sh := a.hostSheet
	a.hostSheet = nil
	a.mu.Unlock()
	if sh != nil {
		mygo.App.WhenReady(func() {
			sh.Dismiss()
		})
	}
}

func (a *mobileApp) onResumeFromBackground() {
	a.mu.Lock()
	susp := a.suspendedAt
	a.suspendedAt = time.Time{}
	a.mu.Unlock()

	if !susp.IsZero() && time.Since(susp) > 10*time.Second {
		a.proxy.ResetRelay()
		go a.probeAndEmit()
	}
	if a.store.BiometricLock() && !susp.IsZero() && time.Since(susp) > 60*time.Second {
		go a.enforceBiometricUnlock()
	}
}

func (a *mobileApp) enforceBiometricUnlock() {
	if !a.unlocking.CompareAndSwap(false, true) {
		return
	}
	defer a.unlocking.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := biometrics.Authenticate(ctx, "解锁 Crewbase"); err != nil {
		mygo.Haptics.Warning()
	}
}

// pollApprovalsLoop quietly refreshes waiting approvals to keep the iOS app badge
// and local notifications in sync even while browsing another tab.
func (a *mobileApp) pollApprovalsLoop() {
	ticker := time.NewTicker(12 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if _, ok := a.store.Active(); !ok {
			mygo.App.SetBadgeCount(0)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		n, title, id, err := a.proxy.FetchPendingApprovals(ctx)
		cancel()
		if err != nil {
			continue
		}
		mygo.App.SetBadgeCount(n)
		if n > 0 && id != "" {
			a.mu.Lock()
			isNew := id != a.lastNotifID
			a.lastNotifID = id
			a.mu.Unlock()
			if isNew {
				mygo.Haptics.Warning()
				_ = mygo.NewNotification(mygo.NotificationOptions{
					Title: "Crewbase 需要你的审批",
					Body:  title,
				}).Show()
			}
		}
	}
}
