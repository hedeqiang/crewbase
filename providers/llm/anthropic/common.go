package anthropic

import "github.com/hedeqiang/crewbase/providers/llm/internal/common"

const CredentialsKey = common.CredentialsKey

type (
	Resolver  = common.Resolver
	ModelSpec = common.ModelSpec

	// TimeoutConfig (headerTimeout, idleTimeout, requestTimeout) bounds a
	// provider's HTTP calls; see common.Timeouts.
	TimeoutConfig = common.TimeoutConfig
)
