package memory

import "strings"

// Volatile diagnostics only. Never persist inputs, provider errors or paths.
// Like shelves, the key includes both the assistant and the private audience.
// All reads and writes hold personalService.mu.
type shelfKey struct{ agent, audience string }
type memoryHealth struct {
	status string
	// Only the newest queued classification can report a transient failure.
	pending string
}

func (s *personalService) mark(id, key, status string) {
	if !strings.HasPrefix(key, "desktop:") {
		return
	}
	k := shelfKey{id, key}
	old := s.health[k].status
	// A quiet turn is not evidence that the last failed write recovered.
	if old == "writeFailed" && status != "saved" && status != "" {
		return
	}
	if s.health == nil {
		s.health = make(map[shelfKey]memoryHealth)
	}
	if status == "" {
		delete(s.health, k)
	} else {
		s.health[k] = memoryHealth{status: status}
	}
	if old != status || status == "saved" {
		personalChanged.Emit(s.c, struct{}{})
	}
}
