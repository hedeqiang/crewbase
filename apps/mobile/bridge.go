package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/biometrics"
)

var mobileStateEvent = mygo.NewEvent[MobileState]("crewbase:mobile-state")

// MobileState is pushed to window.crewbaseMobile.onState(...) whenever hosts,
// active connection, biometric lock, or network reachability changes.
type MobileState struct {
	Connected          bool          `json:"connected"`
	Online             bool          `json:"online"`
	Metered            bool          `json:"metered"`
	ActiveHost         *HostProfile  `json:"activeHost,omitempty"`
	Hosts              []HostProfile `json:"hosts"`
	BiometricLock      bool          `json:"biometricLock"`
	BiometricAvailable string        `json:"biometricAvailable,omitempty"`
	LatencyMs          int64         `json:"latencyMs,omitempty"`
	Platform           string        `json:"platform"`
	Version            string        `json:"version"`
}

// Mobile is the Go side of window.crewbaseMobile, bound via mygo.Bind.
type Mobile struct{ a *mobileApp }

func (m Mobile) State() MobileState { return m.a.snapshotState() }

func (m Mobile) OpenHosts() { m.a.openHostSheet(false) }

func (m Mobile) OpenScanner() { m.a.openHostSheet(true) }

func (m Mobile) SwitchHost(id string) (MobileState, error) {
	if _, ok := m.a.store.SetActive(id); !ok {
		return m.a.snapshotState(), errors.New("未找到该主机配置")
	}
	mygo.Haptics.Selection()
	m.a.applyActiveHost(true)
	return m.a.snapshotState(), nil
}

func (m Mobile) RemoveHost(id string) (MobileState, error) {
	if err := m.a.store.Remove(id); err != nil {
		return m.a.snapshotState(), err
	}
	m.a.applyActiveHost(true)
	return m.a.snapshotState(), nil
}

func (m Mobile) Pair(rawLink string, deviceName string) (MobileState, error) {
	parsed, err := ParsePairInput(rawLink)
	if err != nil {
		return m.a.snapshotState(), err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	prof, tok, err := RedeemPairing(ctx, parsed, deviceName)
	if err != nil {
		mygo.Haptics.Error()
		return m.a.snapshotState(), err
	}
	if _, err := m.a.store.Upsert(prof, tok); err != nil {
		return m.a.snapshotState(), err
	}
	mygo.Haptics.Success()
	m.a.applyActiveHost(true)
	return m.a.snapshotState(), nil
}

func (m Mobile) ConnectDirect(name, rawURL, token string) (MobileState, error) {
	u := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = "http://" + u
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	tier, err := VerifyDirectToken(ctx, u, token)
	if err != nil {
		mygo.Haptics.Error()
		return m.a.snapshotState(), err
	}
	if _, err := m.a.store.Upsert(HostProfile{
		Name:       strings.TrimSpace(name),
		Mode:       "lan",
		URL:        u,
		DeviceName: defaultDeviceName(),
		Tier:       tier,
	}, token); err != nil {
		return m.a.snapshotState(), err
	}
	mygo.Haptics.Success()
	m.a.applyActiveHost(true)
	return m.a.snapshotState(), nil
}

func (m Mobile) Haptic(kind string) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "selection":
		mygo.Haptics.Selection()
	case "medium":
		mygo.Haptics.Medium()
	case "heavy":
		mygo.Haptics.Heavy()
	case "success":
		mygo.Haptics.Success()
	case "warning":
		mygo.Haptics.Warning()
	case "error":
		mygo.Haptics.Error()
	default:
		mygo.Haptics.Light()
	}
}

func (m Mobile) Share(text, rawURL string) error {
	return mygo.Share(mygo.ShareOptions{
		Text: text,
		URL:  rawURL,
	})
}

func (m Mobile) OpenExternal(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return err
	}
	switch u.Scheme {
	case "http", "https", "mailto":
		return mygo.Shell.OpenExternal(u.String())
	}
	return errors.New("only http, https and mailto URLs open outside the app")
}

func (m Mobile) SetTheme(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "dark":
		mygo.SystemBars.SetStyle(mygo.BarStyleLight)
	case "light":
		mygo.SystemBars.SetStyle(mygo.BarStyleDark)
	default:
		mygo.SystemBars.SetStyle(mygo.BarStyleAuto)
	}
}

func (m Mobile) SetBadge(n int) {
	if n < 0 {
		n = 0
	}
	mygo.App.SetBadgeCount(n)
}

func (m Mobile) SetBiometricLock(on bool) (MobileState, error) {
	if on {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := biometrics.Authenticate(ctx, "开启面容 ID / 触控 ID 应用锁"); err != nil {
			return m.a.snapshotState(), err
		}
	}
	if err := m.a.store.SetBiometricLock(on); err != nil {
		return m.a.snapshotState(), err
	}
	m.a.emitState()
	return m.a.snapshotState(), nil
}

// preloadScript injects window.crewbaseMobile into the trusted local proxy origin.
func preloadScript(origin, version string) string {
	o, _ := json.Marshal(origin)
	v, _ := json.Marshal(version)
	p, _ := json.Marshal(runtime.GOOS)
	ev, _ := json.Marshal(mobileStateEvent.Name())
	return `(() => {
  if (window.top !== window || location.origin !== ` + string(o) + ` || !window.mygo) return;
  document.documentElement.dataset.crewbaseMobile = ` + string(p) + `;
  const call = (m, ...a) => window.mygo.call("Mobile." + m, ...a);
  Object.defineProperty(window, "crewbaseMobile", {
    configurable: false, enumerable: false, writable: false,
    value: Object.freeze({
      version: ` + string(v) + `,
      platform: ` + string(p) + `,
      isMobileApp: true,
      state: () => call("State"),
      openHosts: () => call("OpenHosts"),
      openScanner: () => call("OpenScanner"),
      switchHost: (id) => call("SwitchHost", id),
      removeHost: (id) => call("RemoveHost", id),
      pair: (link, deviceName = "") => call("Pair", link, deviceName),
      connectDirect: (name, url, token) => call("ConnectDirect", name, url, token),
      haptic: (kind = "light") => { call("Haptic", kind).catch(() => {}); },
      share: (text, url = "") => call("Share", text || "", url || ""),
      openExternal: (url) => call("OpenExternal", url),
      setTheme: (mode) => { call("SetTheme", mode || "system").catch(() => {}); },
      setBadge: (n) => { call("SetBadge", n | 0).catch(() => {}); },
      setBiometricLock: (on) => call("SetBiometricLock", !!on),
      onState: (fn) => window.mygo.on(` + string(ev) + `, fn),
    }),
  });
})();`
}
