package sshwork

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

const LoginsKey = "ssh.logins"
const KeychainService = "Crewbase SSH"

type Keychain interface {
	Set(string, []byte) error
	Get(string) ([]byte, error)
	Delete(string) error
}

// Only the host holds this store. No API exposes its values to the UI or tools.
type Logins struct {
	mu    sync.Mutex
	dir   string
	store Keychain
}

func NewLogins(root string, store Keychain) *Logins {
	return &Logins{dir: filepath.Join(root, "ssh-identities"), store: store}
}

var (
	errSave   = errors.New("cannot save SSH login in system keychain")
	errLoad   = errors.New("saved SSH login unavailable")
	errForget = errors.New("cannot remove saved SSH login")
)

// Scope the opaque reference to the data root, username, host, port, method
// and verified host key. A changed endpoint cannot reuse a saved password.
func (l *Logins) account(t Target) string {
	b, _ := json.Marshal([]any{l.dir, t.Login, t.Address, t.Port, t.Auth, t.Fingerprint})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Private keys and certificates can exceed platform keychain item limits.
// Keep only their authenticated ciphertext on disk. The passphrase and
// random encryption key are held together in the OS credential store.
type login struct {
	Password   string `json:"password,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
	Key        []byte `json:"key,omitempty"`
}
type identity struct {
	PrivateKey  string
	Certificate string
}

func box(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (l *Logins) save(t Target, c Credentials) (string, error) {
	if l == nil || t.Fingerprint == "" {
		return "", errSave
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	t.Login = rand.Text()
	id := l.account(t)
	path := filepath.Join(l.dir, id)
	var item login
	if t.Auth == "password" {
		item.Password = c.Password
	} else {
		item.Passphrase = c.Passphrase
		item.Key = make([]byte, 32)
		defer clear(item.Key)
		_, _ = rand.Read(item.Key)
		aead, err := box(item.Key)
		if err != nil {
			return "", errSave
		}
		plain, _ := json.Marshal(identity{c.PrivateKey, c.Certificate})
		defer clear(plain)
		if err := atomicfile.WriteFile(path, aead.Seal(nil, nil, plain, []byte(id)), 0600); err != nil {
			return "", errSave
		}
	}
	data, _ := json.Marshal(item)
	defer clear(data)
	if err := l.store.Set(id, data); err != nil {
		if item.Key != nil {
			_ = os.Remove(path)
		}
		return "", errSave
	}
	return t.Login, nil
}

func (l *Logins) load(t Target) (Credentials, error) {
	if l == nil || t.Login == "" || t.Fingerprint == "" {
		return Credentials{}, errLoad
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	id := l.account(t)
	data, err := l.store.Get(id)
	if err != nil {
		return Credentials{}, errLoad
	}
	defer clear(data)
	var item login
	if json.Unmarshal(data, &item) != nil {
		return Credentials{}, errLoad
	}
	if t.Auth == "password" {
		return Credentials{Password: item.Password}, nil
	}
	defer clear(item.Key)
	aead, err := box(item.Key)
	if err != nil {
		return Credentials{}, errLoad
	}
	sealed, err := os.ReadFile(filepath.Join(l.dir, id))
	if err != nil {
		return Credentials{}, errLoad
	}
	plain, err := aead.Open(nil, nil, sealed, []byte(id))
	if err != nil {
		return Credentials{}, errLoad
	}
	defer clear(plain)
	var key identity
	if json.Unmarshal(plain, &key) != nil {
		return Credentials{}, errLoad
	}
	return Credentials{PrivateKey: key.PrivateKey, Certificate: key.Certificate, Passphrase: item.Passphrase}, nil
}

func (l *Logins) remove(t Target) error {
	if l == nil || t.Login == "" {
		return errForget
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	id := l.account(t)
	if err := l.store.Delete(id); err != nil {
		return errForget
	}
	if err := os.Remove(filepath.Join(l.dir, id)); err != nil && !os.IsNotExist(err) {
		return errForget
	}
	return nil
}
