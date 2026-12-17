// Package keychain adapts MyGo's optional write settings to the simple
// Set/Get/Delete interfaces used by SSH logins and mobile pairing.
package keychain

import (
	"runtime"

	"github.com/egoist/mygo"
)

// Store's zero value uses the app identifier, as on mobile.
type Store struct{ mygo.SecretsModule }

// Service shares a named store across the desktop shell and daemon.
func Service(name string) Store {
	return Store{mygo.Secrets.Service(name)}
}

func (s Store) Set(key string, value []byte) error {
	// Bind pairing tokens and SSH logins to this device without requiring
	// a prompt on each background read. On macOS the data protection
	// keychain requires a provisioned access group our builds don't have.
	const local = runtime.GOOS == "ios" || runtime.GOOS == "android" || runtime.GOOS == "windows"
	return s.SecretsModule.Set(key, value, mygo.SecretOptions{ThisDeviceOnly: local})
}
