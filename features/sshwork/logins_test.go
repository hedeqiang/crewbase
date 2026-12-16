package sshwork

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type memoryKeychain map[string][]byte

func (m memoryKeychain) Set(k string, v []byte) error {
	if m == nil {
		return errors.New("locked")
	}
	m[k] = bytes.Clone(v)
	return nil
}
func (m memoryKeychain) Get(k string) ([]byte, error) {
	if v, ok := m[k]; ok {
		return bytes.Clone(v), nil
	}
	return nil, os.ErrNotExist
}
func (m memoryKeychain) Delete(k string) error { delete(m, k); return nil }

func TestScopedLogins(t *testing.T) {
	store := memoryKeychain{}
	logins := NewLogins(t.TempDir(), store)
	target := Target{Address: "demo@server", Port: 22, Auth: "certificate", Fingerprint: "verified"}
	creds := Credentials{Passphrase: "test phrase", PrivateKey: "private test key", Certificate: "user test cert"}
	var err error
	target.Login, err = logins.save(target, creds)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(logins.dir, logins.account(target))
	ciphertext, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{creds.PrivateKey, creds.Certificate, creds.Passphrase} {
		if bytes.Contains(ciphertext, []byte(v)) {
			t.Fatal("identity stored as plaintext")
		}
	}
	other := target
	other.Dir = "/other"
	if c, err := logins.load(other); err != nil || c != creds {
		t.Fatal("could not restore", err)
	}
	for _, alter := range []func(*Target){
		func(v *Target) { v.Address = "demo@other" },
		func(v *Target) { v.Address = "other@server" },
		func(v *Target) { v.Port = 2222 },
		func(v *Target) { v.Auth = "key" },
		func(v *Target) { v.Fingerprint = "replacement" },
		func(v *Target) { v.Login = "different" },
	} {
		v := target
		alter(&v)
		if _, err := logins.load(v); !errors.Is(err, errLoad) {
			t.Fatal("accepted a different endpoint")
		}
	}
	ciphertext[0] ^= 1
	if err := os.WriteFile(path, ciphertext, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := logins.load(target); !errors.Is(err, errLoad) {
		t.Fatal("accepted tampered identity")
	}
	if err := logins.remove(target); err != nil || len(store) != 0 {
		t.Fatal("forget failed", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("identity survived forget")
	}
	if _, err := NewLogins(t.TempDir(), memoryKeychain(nil)).save(target, creds); !errors.Is(err, errSave) {
		t.Fatal("missing keychain accepted")
	}
}
