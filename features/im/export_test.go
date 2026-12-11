package im

import "time"

// SetNow replaces the gateway clock (tests).
func (g *Gateway) SetNow(now func() time.Time) { g.setNow(now) }
