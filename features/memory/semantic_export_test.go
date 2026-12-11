package memory

import "time"

// SetEmbedRetry shortens the neural embedding retry policy (tests).
func SetEmbedRetry(base time.Duration, maxAttempts int) (restore func()) {
	ob, oc, om := embedRetryBase, embedRetryCap, embedMaxAttempts
	embedRetryBase, embedRetryCap, embedMaxAttempts = base, 4*base, maxAttempts
	return func() { embedRetryBase, embedRetryCap, embedMaxAttempts = ob, oc, om }
}
