package mcp

import "time"

// SetCloseTimeoutsForTest overrides session close grace/kill/done timeouts for
// tests. Call only from TestMain before parallel tests begin.
func SetCloseTimeoutsForTest(grace, kill, done time.Duration) {
	closeGraceWait = grace
	closeKillWait = kill
	closeDoneWait = done
}
