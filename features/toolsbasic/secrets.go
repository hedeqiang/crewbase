package toolsbasic

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// CategorySecret is the approval category for secret-collection cards.
// Non-owner team members cannot overwrite the host owner's vault by default.
const CategorySecret = "secret"

var validEnvNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// blockedEnvNames cannot be overridden via bash.secrets because they alter
// program lookup, dynamic loading, or interpreter startup.
var blockedEnvNames = map[string]bool{
	"PATH":                  true,
	"HOME":                  true,
	"SHELL":                 true,
	"IFS":                   true,
	"ENV":                   true,
	"BASH_ENV":              true,
	"LD_PRELOAD":            true,
	"LD_LIBRARY_PATH":       true,
	"LD_AUDIT":              true,
	"DYLD_INSERT_LIBRARIES": true,
	"DYLD_LIBRARY_PATH":     true,
	"DYLD_FRAMEWORK_PATH":   true,
	"NODE_OPTIONS":          true,
	"PYTHONSTARTUP":         true,
	"PYTHONPATH":            true,
	"RUBYOPT":               true,
	"PERL5OPT":              true,
	"GIT_SSH_COMMAND":       true,
	"GIT_EXEC_PATH":         true,
}

func validSecretEnvName(k string) bool {
	if !validEnvNameRe.MatchString(k) {
		return false
	}
	up := strings.ToUpper(k)
	if blockedEnvNames[up] || strings.HasPrefix(up, "LD_") || strings.HasPrefix(up, "DYLD_") {
		return false
	}
	return true
}

func (b *basic) creds() *credentials.Service {
	if b.c == nil {
		return nil
	}
	cs, _ := kernel.Lookup[*credentials.Service](b.c, credentials.ServiceKey)
	return cs
}

func (b *basic) approvals() *approval.Service {
	if b.c == nil {
		return nil
	}
	ap, _ := kernel.Lookup[*approval.Service](b.c, approval.ServiceKey)
	return ap
}

func (b *basic) resolveBashSecrets(ctx context.Context, m map[string]string) ([]string, error) {
	if len(m) == 0 {
		return nil, nil
	}
	cs := b.creds()
	if cs == nil {
		return nil, errors.New("credentials vault is not available")
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if !validSecretEnvName(k) {
			return nil, fmt.Errorf("invalid or disallowed secret environment variable name %q", k)
		}
		ref := strings.TrimSpace(m[k])
		if !credentials.IsUserSecretRef(ref) {
			return nil, fmt.Errorf("secret %q: only user vault references (vault:crewbase/<name>) are allowed", k)
		}
		val, err := cs.Resolve(ctx, ref)
		if err != nil {
			if errors.Is(err, credentials.ErrNotFound) {
				name := strings.TrimPrefix(ref, credentials.UserSecretPrefix)
				return nil, fmt.Errorf("secret %q (%s) is not in the vault; call request_secret(name=%q, ...) to ask the user for it securely", k, ref, name)
			}
			return nil, fmt.Errorf("could not resolve secret %q (%s): %v", k, ref, err)
		}
		out = append(out, k+"="+val)
	}
	return out, nil
}

func (b *basic) requestSecretTool() *tools.Tool {
	return &tools.Tool{
		Name: "request_secret",
		Description: "Ask the user for an API key, token, or password via a secure masked input card and store it directly in the encrypted vault. " +
			"NEVER ask the user to paste secrets into the chat box (chat secrets are redacted and cannot be passed in tool arguments). " +
			"Returns only the vault reference (e.g. vault:crewbase/stripe_api_key), never the plaintext. " +
			"Use the returned reference in bash's `secrets` map (e.g. secrets: {\"STRIPE_API_KEY\": \"vault:crewbase/stripe_api_key\"}) and reference $STRIPE_API_KEY in the command.",
		Params: tools.Schema(map[string]any{
			"name":    tools.Prop("string", "Short identifier for the vault entry, e.g. 'github_token' or 'stripe_api_key'."),
			"reason":  tools.Prop("string", "Clear, plain-language explanation shown to the user of what this secret will be used for."),
			"env_var": tools.Prop("string", "Optional environment variable name you intend to bind it to in bash, e.g. 'GITHUB_TOKEN'."),
		}, "name", "reason"),
		Category: tools.CategoryNone,
		Execute:  b.requestSecret,
	}
}

func (b *basic) requestSecret(ctx context.Context, call tools.Call) (tools.Result, error) {
	var args struct {
		Name   string `json:"name"`
		Reason string `json:"reason"`
		EnvVar string `json:"env_var"`
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		return tools.Errorf("reason is required"), nil
	}
	if len(reason) > 1000 {
		reason = reason[:1000] + "…"
	}
	cs := b.creds()
	if cs == nil {
		return tools.Errorf("credentials vault is not available in this session"), nil
	}
	ap := b.approvals()
	if ap == nil || call.Session == nil {
		return tools.Errorf("cannot prompt the user for a secret in this context"), nil
	}

	name := credentials.NormalizeSecretName(args.Name)
	ref, err := credentials.UserSecretRef(name)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	envHint := strings.TrimSpace(args.EnvVar)
	if envHint != "" && !validSecretEnvName(envHint) {
		envHint = ""
	}
	if envHint == "" {
		cand := strings.ToUpper(regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(name, "_"))
		cand = strings.Trim(cand, "_")
		if validSecretEnvName(cand) {
			envHint = cand
		}
	}

	info := cs.Describe(ref)
	req := approval.Request{
		CallID:   call.ID + "~secret",
		Parent:   call.ID,
		Session:  call.Session.ID(),
		Agent:    call.Agent,
		Tool:     call.Name,
		Category: CategorySecret,
		Summary:  fmt.Sprintf("请求密钥：%s", name),
		Reason:   reason,
		Elicit: &approval.Elicitation{
			Server:     "vault",
			Mode:       "secret",
			Message:    reason,
			SecretName: name,
			EnvHint:    envHint,
			Exists:     info.Configured,
			Masked:     info.Masked,
		},
	}

	d := ap.Ask(ctx, call.Session, req)
	switch d.Outcome {
	case approval.OutcomeAllowedOnce:
		finalName := name
		if rawName, ok := d.Values["name"].(string); ok && strings.TrimSpace(rawName) != "" {
			finalName = credentials.NormalizeSecretName(rawName)
		}
		finalRef, err := credentials.UserSecretRef(finalName)
		if err != nil {
			return tools.Errorf("invalid secret name: %v", err), nil
		}
		reuse, _ := d.Values["reuse"].(bool)
		if reuse {
			existing := cs.Describe(finalRef)
			if !existing.Configured {
				return tools.Errorf("secret %s does not exist in the vault", finalRef), nil
			}
			return secretSuccessResult(finalRef, existing.Masked, envHint, true), nil
		}
		val, _ := d.Values["value"].(string)
		val = strings.TrimSpace(val)
		if val == "" {
			return tools.Errorf("no secret value was provided"), nil
		}
		if err := cs.Set(finalRef, val); err != nil {
			return tools.Errorf("failed to save secret to vault: %v", err), nil
		}
		return secretSuccessResult(finalRef, credentials.Mask(val), envHint, false), nil
	case approval.OutcomeRejected:
		msg := strings.TrimSpace(d.Message)
		if msg != "" {
			return tools.Errorf("user declined to provide secret %q: %s", name, msg), nil
		}
		return tools.Errorf("user declined to provide secret %q", name), nil
	default:
		return tools.Errorf("secret request for %q was dismissed or timed out", name), nil
	}
}

func secretSuccessResult(ref, masked, envHint string, reused bool) tools.Result {
	var sb strings.Builder
	if reused {
		fmt.Fprintf(&sb, "Authorized existing vault secret %s", ref)
	} else {
		fmt.Fprintf(&sb, "Stored secret securely in vault as %s", ref)
	}
	if masked != "" {
		fmt.Fprintf(&sb, " (%s)", masked)
	}
	sb.WriteString(".\n")
	if envHint != "" {
		fmt.Fprintf(&sb, "Use it in bash via secrets: {%q: %q} and reference $%s in the command. Do not print the secret value.", envHint, ref, envHint)
	} else {
		fmt.Fprintf(&sb, "Use it in bash via the `secrets` parameter (mapping an env var name to %q). Do not print the secret value.", ref)
	}
	return tools.Result{
		Content: sb.String(),
		Data: map[string]any{
			"ref":    ref,
			"masked": masked,
			"reused": reused,
			"env":    envHint,
		},
	}
}

// SecretGuidance tells the model how to request and use secrets safely.
const SecretGuidance = "Secrets & API keys: NEVER ask the user to paste API keys, tokens, or passwords directly in chat (they are redacted and unusable in tool arguments). " +
	"Instead, call `request_secret` to show a secure vault input card, then pass the returned `vault:crewbase/<name>` reference via `bash`'s `secrets` parameter (e.g. `secrets: {\"API_KEY\": \"vault:crewbase/my_key\"}`) and reference `$API_KEY` in the shell command."
