import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { detectSecrets, isReservedSecretName, normalizeSecretName, replaceSecretsWithRefs, uniqueName } from "../src/secretDetect.ts";

describe("secretDetect", () => {
  it("detects common API keys, GitHub tokens, AWS keys, Bearer tokens and private keys", () => {
    const msg = [
      "MY_STRIPE_KEY=sk-proj-1234567890abcdef123456",
      "github: ghp_abcdefghijklmnopqrstuvwxyz123456",
      "aws: AKIAIOSFODNN7EXAMPLE",
      "Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
    ].join("\n");
    const found = detectSecrets(msg);
    assert.equal(found.length, 4);
    assert.equal(found[0].suggestedName, "my_stripe_key");
    assert.equal(found[1].suggestedName, "github_token");
    assert.equal(found[2].suggestedName, "aws_access_key");
    assert.equal(found[3].suggestedName, "bearer_token");
  });

  it("ignores normal text, URLs and vault references", () => {
    assert.deepEqual(detectSecrets("Please check https://example.com/api/v1/users and vault:crewbase/github_token"), []);
    assert.deepEqual(detectSecrets("hello world, short text"), []);
  });

  it("does not double-count Bearer sk-... tokens", () => {
    const found = detectSecrets("Authorization: Bearer sk-1234567890abcdefghij");
    assert.equal(found.length, 1);
    assert.equal(found[0].value, "sk-1234567890abcdefghij");
  });

  it("normalizes reserved names safely", () => {
    assert.equal(isReservedSecretName("openai"), true);
    assert.equal(isReservedSecretName("provider-magpie"), true);
    assert.equal(isReservedSecretName("slack-bot"), true);
    assert.equal(normalizeSecretName("openai"), "openai_secret");
    assert.equal(normalizeSecretName("provider-foo"), "user_provider-foo");
    assert.equal(uniqueName("github_token", new Set(["github_token"])), "github_token_2");
  });

  it("replaces secret values with vault references", () => {
    const raw = "Use ghp_abcdefghijklmnopqrstuvwxyz123456 to clone the repo";
    const out = replaceSecretsWithRefs(raw, [{ value: "ghp_abcdefghijklmnopqrstuvwxyz123456", name: "github_token" }]);
    assert.equal(out, "Use vault:crewbase/github_token to clone the repo");
  });
});
