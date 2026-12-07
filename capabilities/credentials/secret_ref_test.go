package credentials

import "testing"

func TestSecretNameAndRef(t *testing.T) {
	for _, good := range []string{"github_token", "stripe-api-key", "notion.token", "my_key@prod"} {
		if !ValidSecretName(good) {
			t.Errorf("ValidSecretName(%q) = false", good)
		}
		if IsReservedSecretName(good) {
			t.Errorf("IsReservedSecretName(%q) = true", good)
		}
		ref, err := UserSecretRef(good)
		if err != nil || ref != "vault:crewbase/"+good {
			t.Errorf("UserSecretRef(%q) = %q, %v", good, ref, err)
		}
		if !IsUserSecretRef(ref) {
			t.Errorf("IsUserSecretRef(%q) = false", ref)
		}
	}

	for _, reserved := range []string{
		"openai", "anthropic", "gemini", "deepseek",
		"provider-magpie", "mcp-github-token", "mcp-oauth-linear",
		"im-telegram-bot", "slack-bot", "feishu-app", "agentdocs-admin",
	} {
		if !IsReservedSecretName(reserved) {
			t.Errorf("IsReservedSecretName(%q) = false, want true", reserved)
		}
		if _, err := UserSecretRef(reserved); err == nil {
			t.Errorf("UserSecretRef(%q) succeeded, want error", reserved)
		}
		if IsUserSecretRef("vault:crewbase/" + reserved) {
			t.Errorf("IsUserSecretRef(%q) = true, want false", reserved)
		}
	}

	for _, badRef := range []string{
		"env:HOME",
		"mem:ephemeral",
		"keychain:crewbase/github_token",
		"vault:other/foo",
		"vault:crewbase/",
		"vault:crewbase/a/b",
		"vault:crewbase/has space",
	} {
		if IsUserSecretRef(badRef) {
			t.Errorf("IsUserSecretRef(%q) = true, want false", badRef)
		}
	}

	cases := map[string]string{
		"STRIPE_API_KEY":             "stripe_api_key",
		"My GitHub Token!":           "my_github_token",
		"openai":                     "openai_secret",
		"provider-custom":            "user_provider-custom",
		"slack-bot":                  "slack-bot_secret",
		"vault:crewbase/my_key":      "my_key",
		"   ":                        "secret",
	}
	for in, want := range cases {
		got := NormalizeSecretName(in)
		if got != want {
			t.Errorf("NormalizeSecretName(%q) = %q, want %q", in, got, want)
		}
		if !ValidSecretName(got) || IsReservedSecretName(got) {
			t.Errorf("NormalizeSecretName(%q) produced unsafe %q", in, got)
		}
	}
}
