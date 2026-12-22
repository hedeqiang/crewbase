package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/relay"
)

// ParsedPair holds the normalized fields extracted from any Crewbase pairing
// QR code, deep link (crewbase://pair?...), or direct connection URL.
type ParsedPair struct {
	Mode    string // "lan" | "relay"
	BaseURL string // Direct gateway (LAN or Tailscale) or Relay server base URL
	HostID  string // Relay host ID
	HostKey string // Relay static P-256 public key (base64url)
	Code    string // One-time 8-char pairing code
	Token   string // Direct Bearer token (optional manual flow)
	Name    string // Optional display name
}

// ParsePairInput parses:
//  1. Direct QR link: http://192.168.1.10:7788/#/pair?code=ABCD1234
//     https://desk.example.ts.net:8443/#/pair?code=ABCD-2345
//  2. Relay QR link:  https://relay.example.com/#/pair?host=H&key=K&code=ABCD1234
//  3. Deep link:      crewbase://pair?url=http://...&code=ABCD1234
//     crewbase://pair?relay=https://...&host=H&key=K&code=ABCD1234
//  4. Direct token:   http://192.168.1.10:7788/?token=xxxx
func ParsePairInput(raw string) (ParsedPair, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ParsedPair{}, errors.New("请输入或扫描配对链接")
	}
	if !strings.Contains(s, "://") && strings.Contains(s, ":") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ParsedPair{}, fmt.Errorf("无效的配对链接：%w", err)
	}

	q := url.Values{}
	for k, vs := range u.Query() {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	// Crewbase SPA puts pairing params in the hash fragment: /#/pair?host=...&key=...&code=...
	if frag := strings.TrimSpace(u.Fragment); frag != "" {
		if idx := strings.IndexByte(frag, '?'); idx >= 0 {
			if fq, err := url.ParseQuery(frag[idx+1:]); err == nil {
				for k, vs := range fq {
					for _, v := range vs {
						q.Add(k, v)
					}
				}
			}
		}
	}

	out := ParsedPair{
		HostID:  strings.TrimSpace(q.Get("host")),
		HostKey: strings.TrimSpace(q.Get("key")),
		Code:    strings.TrimSpace(q.Get("code")),
		Token:   strings.TrimSpace(q.Get("token")),
		Name:    strings.TrimSpace(q.Get("name")),
	}

	switch strings.ToLower(u.Scheme) {
	case "crewbase":
		if r := strings.TrimSpace(q.Get("relay")); r != "" {
			out.BaseURL = strings.TrimRight(r, "/")
		} else if target := strings.TrimSpace(q.Get("url")); target != "" {
			out.BaseURL = strings.TrimRight(target, "/")
		}
	case "http", "https":
		out.BaseURL = strings.TrimRight(u.Scheme+"://"+u.Host, "/")
	default:
		// Bare host:port (e.g. "192.168.1.10:7788")
		if !strings.Contains(s, "://") && strings.Contains(s, ":") {
			return ParsePairInput("http://" + s)
		}
		return ParsedPair{}, fmt.Errorf("不支持的链接协议 %q", u.Scheme)
	}

	if out.BaseURL == "" {
		return ParsedPair{}, errors.New("链接中缺少主机或中继地址")
	}
	if out.HostID != "" && out.HostKey != "" {
		out.Mode = "relay"
	} else {
		out.Mode = "lan"
	}
	if out.Code == "" && out.Token == "" {
		return ParsedPair{}, errors.New("链接中缺少配对码（code）或访问令牌（token）")
	}
	return out, nil
}

func defaultDeviceName() string {
	if runtime.GOOS == "ios" {
		return "Crewbase iPhone"
	}
	if runtime.GOOS == "android" {
		return "Crewbase Android"
	}
	if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
		return strings.TrimSpace(h)
	}
	return "Crewbase Mobile"
}

type pairAPIResponse struct {
	Token  string `json:"token"`
	Device struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Tier string `json:"tier"`
		Via  string `json:"via"`
	} `json:"device"`
}

// RedeemPairing exchanges a one-time pairing code (over LAN or E2E Relay) or
// verifies a direct Bearer token, returning a ready-to-save HostProfile + token.
func RedeemPairing(ctx context.Context, parsed ParsedPair, deviceName string) (HostProfile, string, error) {
	if strings.TrimSpace(deviceName) == "" {
		deviceName = defaultDeviceName()
	}
	platform := runtime.GOOS
	if platform != "ios" && platform != "android" {
		platform = "ios"
	}

	// Case 1: Direct Bearer token flow (manual URL + token)
	if parsed.Code == "" && parsed.Token != "" {
		if parsed.Mode != "lan" {
			return HostProfile{}, "", errors.New("直连令牌模式仅支持局域网 / HTTPS 主机地址")
		}
		tier, err := VerifyDirectToken(ctx, parsed.BaseURL, parsed.Token)
		if err != nil {
			return HostProfile{}, "", err
		}
		prof := HostProfile{
			Name:       parsed.Name,
			Mode:       "lan",
			URL:        parsed.BaseURL,
			DeviceName: deviceName,
			Tier:       tier,
		}
		return prof, parsed.Token, nil
	}

	// Case 2: Standard one-time pairing code exchange (`POST /api/pair`)
	reqBody, _ := json.Marshal(map[string]string{
		"code":     strings.ToUpper(strings.TrimSpace(parsed.Code)),
		"name":     deviceName,
		"platform": platform,
	})

	var respBody []byte
	var status int

	if parsed.Mode == "relay" {
		pubBytes, err := decodeB64URL(parsed.HostKey)
		if err != nil {
			return HostProfile{}, "", fmt.Errorf("无效的中继公钥：%w", err)
		}
		tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cl, err := relay.Connect(tctx, parsed.BaseURL, parsed.HostID, pubBytes)
		if err != nil {
			return HostProfile{}, "", fmt.Errorf("连接加密中继失败：%w", err)
		}
		defer cl.Close()
		r, err := cl.Do(tctx, "POST", "/api/pair", map[string]string{"Content-Type": "application/json"}, reqBody)
		if err != nil {
			return HostProfile{}, "", fmt.Errorf("中继配对请求失败：%w", err)
		}
		status, respBody = r.Status, r.Body
	} else {
		tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(tctx, "POST", parsed.BaseURL+"/api/pair", bytes.NewReader(reqBody))
		if err != nil {
			return HostProfile{}, "", err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if err != nil {
			return HostProfile{}, "", fmt.Errorf("无法连接主机 %s：%w", parsed.BaseURL, err)
		}
		defer resp.Body.Close()
		status = resp.StatusCode
		respBody, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	}

	if status >= 400 {
		return HostProfile{}, "", fmt.Errorf("配对失败（HTTP %d）：%s", status, extractAPIError(respBody))
	}
	var pr pairAPIResponse
	if err := json.Unmarshal(respBody, &pr); err != nil || strings.TrimSpace(pr.Token) == "" {
		return HostProfile{}, "", errors.New("主机返回了无效的配对响应")
	}

	prof := HostProfile{
		Name:       parsed.Name,
		Mode:       parsed.Mode,
		URL:        parsed.BaseURL,
		HostID:     parsed.HostID,
		HostKey:    parsed.HostKey,
		DeviceID:   pr.Device.ID,
		DeviceName: pr.Device.Name,
		Tier:       pr.Device.Tier,
	}
	return prof, pr.Token, nil
}

// VerifyDirectToken probes GET /api/whoami to confirm a direct LAN/HTTPS host & Bearer token.
func VerifyDirectToken(ctx context.Context, baseURL, token string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" || strings.TrimSpace(token) == "" {
		return "", errors.New("主机地址与访问令牌均不能为空")
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, "GET", baseURL+"/api/whoami", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return "", fmt.Errorf("无法连接到 %s：%w", baseURL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return "", errors.New("令牌无效或已被撤销")
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("连接校验失败（HTTP %d）：%s", resp.StatusCode, extractAPIError(body))
	}
	var who struct {
		Tier string `json:"tier"`
	}
	_ = json.Unmarshal(body, &who)
	if who.Tier == "" {
		who.Tier = "mobile"
	}
	return who.Tier, nil
}

func decodeB64URL(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

func extractAPIError(body []byte) string {
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &env) == nil {
		if env.Error.Message != "" {
			return env.Error.Message
		}
		if env.Message != "" {
			return env.Message
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 160 {
		return s[:160] + "…"
	}
	if s == "" {
		return "未知错误"
	}
	return s
}
