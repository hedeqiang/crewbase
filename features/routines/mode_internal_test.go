package routines

import (
	"strings"
	"testing"
)

// The routine tools answer with modeOf's error: it must offer every mode
// a routine accepts, read-only included.
func TestModeErrorListsAcceptedModes(t *testing.T) {
	_, err := modeOf("bogus")
	if err == nil || !strings.Contains(err.Error(), "read-only") || !strings.Contains(err.Error(), `"bogus"`) {
		t.Fatalf("%v", err)
	}
}
