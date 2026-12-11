// Package ids mints short random identifiers.
package ids

import (
	"crypto/rand"
	"encoding/hex"
)

// New returns prefix followed by nbytes of crypto-random data in lowercase
// hex (2*nbytes characters). The prefix is used verbatim, so include any
// separator ("ds_", "team-") in it.
func New(prefix string, nbytes int) string {
	b := make([]byte, max(nbytes, 0))
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}
