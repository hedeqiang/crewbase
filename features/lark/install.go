package lark

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func binName() string {
	if runtime.GOOS == "windows" {
		return "lark-cli.exe"
	}
	return "lark-cli"
}

func (s *Service) managedBinPath() string {
	return filepath.Join(s.apps, "bin", binName())
}

// resolveBinary returns the active lark-cli binary path (override > managed > PATH).
func (s *Service) resolveBinary() string {
	p, _ := s.resolveBinaryWithKind()
	return p
}

func (s *Service) resolveBinaryWithKind() (path string, managed bool) {
	if s.cfg.Binary != "" {
		if st, err := os.Stat(s.cfg.Binary); err == nil && !st.IsDir() {
			return s.cfg.Binary, true
		}
	}
	mp := s.managedBinPath()
	if st, err := os.Stat(mp); err == nil && !st.IsDir() {
		return mp, true
	}
	if p, err := exec.LookPath(binName()); err == nil && p != "" {
		return p, false
	}
	return "", false
}

// Latest queries GitHub Releases (with npmmirror fallback) for the newest lark-cli version.
func (s *Service) Latest(ctx context.Context) (string, error) {
	v, err := s.latestFromGitHub(ctx)
	if err != nil {
		if mv, merr := s.latestFromMirror(ctx); merr == nil && mv != "" {
			v = mv
			err = nil
		}
	}
	if err != nil {
		return "", err
	}
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	s.mu.Lock()
	s.latest = v
	s.mu.Unlock()
	return v, nil
}

func (s *Service) latestFromGitHub(ctx context.Context) (string, error) {
	url := strings.TrimRight(s.cfg.GitHubAPI, "/") + "/repos/" + Repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Crewbase")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github releases: HTTP %d", resp.StatusCode)
	}
	var body struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", err
	}
	if body.TagName == "" {
		return "", errors.New("github releases: empty tag_name")
	}
	return strings.TrimPrefix(body.TagName, "v"), nil
}

func (s *Service) latestFromMirror(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://registry.npmmirror.com/@larksuite/cli/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Crewbase")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("npmmirror: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", err
	}
	if body.Version == "" {
		return "", errors.New("npmmirror: empty version")
	}
	return strings.TrimPrefix(body.Version, "v"), nil
}

func archiveNameFor(version, goos, goarch string) (string, error) {
	ext := ".tar.gz"
	switch goos {
	case "darwin", "linux":
	case "windows":
		ext = ".zip"
	default:
		return "", fmt.Errorf("unsupported OS %q", goos)
	}
	switch goarch {
	case "amd64", "arm64":
	case "riscv64":
		if goos != "linux" {
			return "", fmt.Errorf("unsupported arch %q on %s", goarch, goos)
		}
	default:
		return "", fmt.Errorf("unsupported arch %q", goarch)
	}
	return fmt.Sprintf("lark-cli-%s-%s-%s%s", version, goos, goarch, ext), nil
}

// Install downloads the official prebuilt lark-cli binary, verifies its SHA-256
// against checksums.txt, installs it into <dir>/apps/lark/bin/, and enables it.
func (s *Service) Install(ctx context.Context, version string) (Status, error) {
	s.mu.Lock()
	if s.busy != "" {
		s.mu.Unlock()
		return Status{}, errors.New("another lark-cli operation is in progress")
	}
	s.busy = "installing"
	s.lastErr = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = ""
		s.mu.Unlock()
	}()

	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if ver == "" {
		var err error
		ver, err = s.Latest(ctx)
		if err != nil {
			s.setError(err)
			return s.Status(ctx), fmt.Errorf("resolve latest lark-cli version: %w", err)
		}
	}
	archive, err := archiveNameFor(ver, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		s.setError(err)
		return s.Status(ctx), err
	}

	// Download checksums.txt and archive from GitHub Releases, falling back to npmmirror.
	bases := []string{
		strings.TrimRight(s.cfg.ReleaseURL, "/") + "/v" + ver,
		strings.TrimRight(s.cfg.MirrorURL, "/") + "/v" + ver,
	}
	var expectedHash string
	var archiveBytes []byte
	var lastErr error
	for _, base := range bases {
		if base == "/v"+ver {
			continue
		}
		csBytes, err := s.fetchBytes(ctx, base+"/checksums.txt", 1<<20)
		if err != nil {
			lastErr = fmt.Errorf("download checksums from %s: %w", base, err)
			continue
		}
		h, ok := parseChecksum(string(csBytes), archive)
		if !ok {
			lastErr = fmt.Errorf("checksum for %s not found in %s/checksums.txt", archive, base)
			continue
		}
		ab, err := s.fetchBytes(ctx, base+"/"+archive, 100<<20)
		if err != nil {
			lastErr = fmt.Errorf("download %s from %s: %w", archive, base, err)
			continue
		}
		expectedHash = h
		archiveBytes = ab
		lastErr = nil
		break
	}
	if lastErr != nil {
		s.setError(lastErr)
		return s.Status(ctx), lastErr
	}

	sum := sha256.Sum256(archiveBytes)
	gotHash := hex.EncodeToString(sum[:])
	if !strings.EqualFold(gotHash, expectedHash) {
		err := fmt.Errorf("checksum mismatch for %s: got %s, want %s", archive, gotHash, expectedHash)
		s.setError(err)
		return s.Status(ctx), err
	}

	binBytes, err := extractBinary(archive, archiveBytes)
	if err != nil {
		s.setError(err)
		return s.Status(ctx), fmt.Errorf("extract %s: %w", archive, err)
	}

	dst := s.managedBinPath()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		s.setError(err)
		return s.Status(ctx), err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, binBytes, 0o755); err != nil {
		s.setError(err)
		return s.Status(ctx), err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		s.setError(err)
		return s.Status(ctx), err
	}

	s.mu.Lock()
	s.st.Version = ver
	s.st.Enabled = true
	s.lastErr = ""
	s.authAt = time.Time{}
	s.skillsAt = time.Time{}
	err = s.saveStateLocked()
	s.mu.Unlock()
	if err != nil {
		return s.Status(ctx), err
	}

	s.mountTools()
	s.syncManagedSkill()
	return s.Status(ctx), nil
}

func (s *Service) setError(err error) {
	s.mu.Lock()
	if err != nil {
		s.lastErr = err.Error()
	} else {
		s.lastErr = ""
	}
	s.mu.Unlock()
}

func (s *Service) fetchBytes(ctx context.Context, url string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Crewbase")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func parseChecksum(content, filename string) (string, bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == filename || filepath.Base(name) == filename {
			return fields[0], true
		}
	}
	return "", false
}

func extractBinary(archiveName string, data []byte) ([]byte, error) {
	want := binName()
	if strings.HasSuffix(archiveName, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			if filepath.Base(f.Name) == want {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, 100<<20))
			}
		}
		return nil, fmt.Errorf("%s not found in zip archive", want)
	}
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == want {
			return io.ReadAll(io.LimitReader(tr, 100<<20))
		}
	}
	return nil, fmt.Errorf("%s not found in tar.gz archive", want)
}

func (s *Service) detectVersion(ctx context.Context, bin string) string {
	s.mu.Lock()
	saved := s.st.Version
	s.mu.Unlock()
	if saved != "" && bin == s.managedBinPath() {
		return saved
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := s.execBin(tctx, bin, []string{"--version"}, "", "")
	if err != nil {
		return saved
	}
	out := strings.TrimSpace(res.Stdout)
	if out == "" {
		out = strings.TrimSpace(res.Stderr)
	}
	// Handles outputs like "lark-cli version 1.0.100" or "v1.0.100"
	fields := strings.Fields(out)
	for i := len(fields) - 1; i >= 0; i-- {
		cand := strings.TrimPrefix(fields[i], "v")
		if len(cand) > 0 && cand[0] >= '0' && cand[0] <= '9' {
			return cand
		}
	}
	return saved
}
