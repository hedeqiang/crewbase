package sshwork

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Credentials enter only via the local owner’s connect request. Never include
// them in a Target, tool call, subprocess or log.
type Credentials struct {
	ExpectedDir string `json:"expectedDir,omitempty"`
	Remember    bool   `json:"remember,omitempty"`
	Password    string `json:"password"`
	PrivateKey  string `json:"privateKey"`
	Passphrase  string `json:"passphrase"`
	Certificate string `json:"certificate"`
}

func (c Credentials) method(mode string) (ssh.AuthMethod, error) {
	if mode == "password" {
		if len(c.Password) == 0 || len(c.Password) > 16384 {
			return nil, errors.New("invalid SSH password length")
		}
		return ssh.Password(c.Password), nil
	}
	if mode != "key" && mode != "certificate" {
		return nil, errors.New("unknown SSH authentication method")
	}
	if len(c.PrivateKey) == 0 || len(c.PrivateKey) > 65536 || len(c.Certificate) > 65536 || len(c.Passphrase) > 16384 {
		return nil, errors.New("invalid SSH key or certificate length")
	}
	key := []byte(c.PrivateKey)
	defer clear(key)
	signer, err := ssh.ParsePrivateKey(key)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		if c.Passphrase == "" {
			return nil, errors.New("private key requires a passphrase")
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(c.Passphrase))
		if err != nil {
			return nil, errors.New("cannot unlock SSH private key")
		}
	}
	if err != nil {
		return nil, errors.New("invalid SSH private key")
	}
	if mode == "certificate" {
		pub, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(c.Certificate))
		cert, ok := pub.(*ssh.Certificate)
		if err != nil || !ok || cert.CertType != ssh.UserCert || len(strings.TrimSpace(string(rest))) > 0 {
			return nil, errors.New("expected an OpenSSH user certificate")
		}
		now := uint64(time.Now().Unix())
		if now < cert.ValidAfter || now >= cert.ValidBefore {
			return nil, errors.New("SSH certificate expired or not yet valid")
		}
		signer, err = ssh.NewCertSigner(cert, signer)
		if err != nil {
			return nil, errors.New("SSH certificate does not match private key")
		}
	}
	return ssh.PublicKeys(signer), nil
}

// UnverifiedHost is returned before user authentication, never after sending
// a password. The next handshake must present this exact host key.
type UnverifiedHost struct {
	Fingerprint string `json:"verifyHost"`
	Algorithm   string `json:"algorithm"`
}

func (*UnverifiedHost) Error() string { return "verify SSH host fingerprint" }

func hostVerifier(pin string) (ssh.HostKeyCallback, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, name := range []string{filepath.Join(home, ".ssh", "known_hosts"), "/etc/ssh/ssh_known_hosts"} {
		if _, err := os.Stat(name); err == nil {
			files = append(files, name)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	known, err := knownhosts.New(files...)
	if err != nil {
		return nil, errors.New("cannot parse SSH known_hosts")
	}
	return func(addr string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		if pin != "" && pin != fp {
			return errors.New("SSH host fingerprint changed")
		}
		err := known(addr, remote, key)
		if err == nil {
			return nil
		}
		var unknown *knownhosts.KeyError
		if !errors.As(err, &unknown) || len(unknown.Want) != 0 {
			return errors.New("SSH host key conflicts with known_hosts")
		}
		if pin == fp {
			return nil
		}
		return &UnverifiedHost{Fingerprint: fp, Algorithm: key.Type()}
	}, nil
}

type transport struct {
	*ssh.Client
	fingerprint string
	done        chan struct{}
}

func (c *transport) disconnected() bool {
	if c == nil {
		return false
	} // Local OpenSSH opens a fresh connection per command.
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func dial(ctx context.Context, t Target, c Credentials) (*transport, error) {
	user, host, ok := strings.Cut(t.Address, "@")
	if !ok {
		return nil, errors.New("expected user@host for direct SSH authentication")
	}
	port := t.Port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	verify, err := hostVerifier(t.Fingerprint)
	if err != nil {
		return nil, err
	}
	method, err := c.method(t.Auth)
	if err != nil {
		return nil, err
	}
	var fingerprint string
	cfg := &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{method}, HostKeyCallback: func(addr string, remote net.Addr, key ssh.PublicKey) error {
		if err := verify(addr, remote, key); err != nil {
			return err
		}
		fingerprint = ssh.FingerprintSHA256(key)
		return nil
	}}
	defer clear(cfg.Auth)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	stop()
	if err != nil {
		_ = conn.Close()
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, errors.New("SSH authentication failed")
		}
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	client := &transport{Client: ssh.NewClient(cc, chans, reqs), fingerprint: fingerprint, done: make(chan struct{})}
	go keepAlive(client)
	return client, nil
}

func keepAlive(c *transport) {
	ticker := time.NewTicker(8 * time.Second)
	defer ticker.Stop()
	go func() { _ = c.Wait(); close(c.done) }()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			timer := time.AfterFunc(12*time.Second, func() { _ = c.Close() })
			_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
			timer.Stop()
			if err != nil {
				_ = c.Close()
				return
			}
		}
	}
}
