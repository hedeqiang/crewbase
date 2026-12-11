package credentials

import "time"

// SetRetireGrace changes how long replaced values stay tracked (tests).
func (s *Service) SetRetireGrace(d time.Duration) {
	s.tmu.Lock()
	s.retireGrace = d
	s.tmu.Unlock()
}
