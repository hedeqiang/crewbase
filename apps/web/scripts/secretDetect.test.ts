import { describe, it } from "node:test";
import assert from "node:assert/strict";
import {
  detectSecrets,
  isReservedSecretName,
  isValidSecretName,
  maskSecret,
  normalizeSecretName,
  replaceSecretsWithRefs,
  uniqueName,
  validateSecretName,
} from "../src/lib/secretDetect.ts";
import { mayContainSecret } from "../src/lib/secretFastCheck.ts";

// Construct synthetic test fixtures dynamically so no commit contains literal secret patterns.
const synth = (...parts: string[]) => parts.join("");

describe("secretDetect", () => {
  it("detects vendor API keys, tokens, Feishu secrets, Bearer tokens, and explicit high-entropy assignments", () => {
    const openaiKey = synth("sk", "-proj-", "8Kj2mN9pQ4rS7tU1vW3xY5zA6bC0dE4f9a");
    const anthropicKey = synth("sk", "-ant-api03-", "9Lm2nO4pQ6rS8tU0vW2xY4zA6bC8dE0fG2h");
    const ghClassic = synth("ghp", "_", "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8");
    const ghFine = synth("github", "_pat_", "11ABCDEFG0123456789_aBcDeFgHiJkLmNoPqRsTuVwXyZ0123456789");
    const awsKey = synth("AKIA", "47CR2N8Q9X5M7K2P");
    const awsSecret = synth("wJalrXUtnFEMI/", "K7MDENG/", "bPxRfiCYz9K3M8pQ2r");
    const slackBot = ["xoxb", "123456789012", "1234567890123", "aBcDeFgHiJkLmNoPqRsTuVwX"].join("-");
    const slackApp = ["xapp", "1", "A0123456789", "1234567890123", "9f8e7d6c5b4a3210fedcba9876543210"].join("-");
    const googleKey = synth("AIza", "SyB9kLmNoPqRsTuVwXyZ0123456789aBcDe");
    const stripeKey = ["rk", "live", "51N9kLmNoPqRsTuVwXyZ0123456789"].join("_");
    const feishuSecret = synth("f8a9b0c1d2e3f4a5", "b6c7d8e9f0a1b2c3");
    const bearerJwt = [
      "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
      "eyJzdWIiOiIxMjM0NTY3ODkwIn0",
      "dozjgNryP4J3jVmNHl0w5N",
    ].join(".");
    const genericSecret = synth("9kLm2nO4pQ6r", "S8tU0vW2xY4z");

    const msg = [
      `OPENAI_API_KEY=${openaiKey}`,
      `anthropic: ${anthropicKey}`,
      `github: ${ghClassic}`,
      `gh2: ${ghFine}`,
      `aws: ${awsKey}`,
      `AWS_SECRET_ACCESS_KEY=${awsSecret}`,
      `slack: ${slackBot}`,
      `slack_app: ${slackApp}`,
      `google: ${googleKey}`,
      `stripe: ${stripeKey}`,
      `FEISHU_APP_SECRET=${feishuSecret}`,
      `Authorization: Bearer ${bearerJwt}`,
      `MY_CUSTOM_API_KEY=${genericSecret}`,
    ].join("\n");

    const found = detectSecrets(msg);
    assert.equal(found.length, 13);

    assert.equal(found[0].kind, "openai");
    assert.equal(found[0].label, "OpenAI API Key");
    assert.equal(found[0].masked, "sk-proj-…4f9a");
    assert.equal(found[0].suggestedName, "openai_api_key");

    assert.equal(found[1].kind, "anthropic");
    assert.equal(found[1].label, "Anthropic API Key");
    assert.equal(found[1].suggestedName, "anthropic_api_key");

    assert.equal(found[2].kind, "github");
    assert.equal(found[2].label, "GitHub Token");
    assert.equal(found[2].suggestedName, "github_token");

    assert.equal(found[3].kind, "github");
    assert.equal(found[3].suggestedName, "github_token_2");

    assert.equal(found[4].kind, "aws");
    assert.equal(found[4].label, "AWS Access Key");
    assert.equal(found[4].suggestedName, "aws_access_key");

    assert.equal(found[5].kind, "aws");
    assert.equal(found[5].label, "AWS Secret Key");
    assert.equal(found[5].suggestedName, "aws_secret_access_key");

    assert.equal(found[6].kind, "slack");
    assert.equal(found[6].label, "Slack Token");
    assert.equal(found[6].suggestedName, "slack_token");

    assert.equal(found[7].kind, "slack");
    assert.equal(found[7].suggestedName, "slack_app");

    assert.equal(found[8].kind, "google");
    assert.equal(found[8].label, "Google API Key");

    assert.equal(found[9].kind, "stripe");
    assert.equal(found[9].label, "Stripe API Key");

    assert.equal(found[10].kind, "feishu");
    assert.equal(found[10].label, "Feishu / Lark Secret");
    assert.equal(found[10].suggestedName, "feishu_app_secret");

    assert.equal(found[11].kind, "bearer");
    assert.equal(found[11].label, "Bearer Token");
    assert.equal(found[11].suggestedName, "bearer_token");

    assert.equal(found[12].kind, "env_secret");
    assert.equal(found[12].suggestedName, "my_custom_api_key");

    // Verify exact offsets match source text for every detected secret.
    for (const item of found) {
      assert.equal(msg.slice(item.start, item.end), item.value);
      assert.ok(!item.masked.includes(item.value), "masked preview must never expose full secret");
    }
  });

  it("detects PEM private keys and masks them without leaking key material", () => {
    const pem = [
      synth("-----BEGIN ", "RSA PRIVATE KEY-----"),
      "MIIEowIBAAKCAQEA7V5k9mN2pQ4rS7tU1vW3xY5zA6bC0dE4f9aB1cD2eF3gH4iJ5",
      "kL6mN7oP8qR9sT0uV1wX2yZ3aB4cD5eF6gH7iJ8kL9mN0oP1qR2sT3uV4wX5yZ6A",
      synth("-----END ", "RSA PRIVATE KEY-----"),
    ].join("\n");
    const msg = `Here is the key:\n${pem}\nPlease deploy.`;
    const found = detectSecrets(msg);
    assert.equal(found.length, 1);
    assert.equal(found[0].kind, "pem_private_key");
    assert.equal(found[0].label, "PEM Private Key");
    assert.equal(found[0].masked, "RSA PRIVATE KEY");
    assert.equal(found[0].suggestedName, "private_key");
    assert.equal(msg.slice(found[0].start, found[0].end), pem);
  });

  it("enforces matching PEM BEGIN/END types and never spans across another BEGIN block", () => {
    const validEc = [
      synth("-----BEGIN ", "EC PRIVATE KEY-----"),
      "MHcCAQEEIP4k9mN2pQ4rS7tU1vW3xY5zA6bC0dE4f9aB1cD2eF3gH4iJ5kL6mN7",
      synth("-----END ", "EC PRIVATE KEY-----"),
    ].join("\n");
    const msg = [
      synth("-----BEGIN ", "RSA PRIVATE KEY-----"),
      "unclosed header in docs",
      validEc,
    ].join("\n");
    const found = detectSecrets(msg);
    assert.equal(found.length, 1);
    assert.equal(found[0].value, validEc);
    assert.equal(found[0].masked, "EC PRIVATE KEY");

    const mismatched = [
      synth("-----BEGIN ", "RSA PRIVATE KEY-----"),
      "MIIEowIBAAKCAQEA7V5k9mN2pQ4rS7tU1vW3xY5zA6bC0dE4f9aB1cD2eF3gH4iJ5",
      synth("-----END ", "EC PRIVATE KEY-----"),
    ].join("\n");
    assert.deepEqual(detectSecrets(mismatched), []);
  });

  it("filters obvious placeholders, repeated characters, example keys, code identifiers, hyphenated words, and long vault references", () => {
    const safeSamples = [
      "Please check https://example.com/api/v1/users and vault:crewbase/github_token",
      "Use vault:openai_api_key or env:OPENAI_API_KEY in config",
      synth("vault:crewbase/", "sk", "-proj-8Kj2mN9pQ4rS7tU1vW3xY5zA6bC0dE4f9a"),
      synth("vault:crewbase/very_long_organization_prefix_over_32_chars_", "sk", "-proj-8Kj2mN9pQ4rS7tU1vW3xY5zA6bC0dE4f9a"),
      "branch sk-feature-web-vault-secret and sk-proj-my-feature-branch-name",
      "OPENAI_API_KEY=sk-xxx",
      "OPENAI_API_KEY=sk-xxxxxxxxxxxxxxxxxxxxxxxx",
      "OPENAI_API_KEY=sk-your-key",
      "OPENAI_API_KEY=sk-proj-your_openai_api_key_here",
      "OPENAI_API_KEY=sk-example-key-1234567890abcdef",
      "OPENAI_API_KEY=sk-placeholder-1234567890abcdef",
      synth("GITHUB_TOKEN=", "ghp", "_0000000000000000000000000000"),
      synth("GITHUB_TOKEN=", "ghp", "_abababababababababababababab"),
      synth("AWS_ACCESS_KEY_ID=", "AKIA", "IOSFODNN7EXAMPLE"),
      "API_KEY=your_api_key_here_123456",
      "SECRET=placeholder_secret_123456",
      "const apiKey = process.env.OPENAI_API_KEY;",
      "const secret = myLocalConfigValue;",
      "Authorization: Bearer your_access_token_placeholder",
      synth("-----BEGIN ", "PRIVATE KEY-----\n...placeholder...\n-----END ", "PRIVATE KEY-----"),
      "hello world, short text",
    ];
    for (const sample of safeSamples) {
      assert.deepEqual(detectSecrets(sample), [], `should not flag: ${sample}`);
    }
  });

  it("does not double-count Bearer sk-... tokens", () => {
    const token = synth("sk", "-1234567890abcdefghij");
    const found = detectSecrets(`Authorization: Bearer ${token}`);
    assert.equal(found.length, 1);
    assert.equal(found[0].value, token);
    assert.equal(found[0].kind, "openai");
  });

  it("tracks multiple occurrences of the same secret and replaces all of them accurately", () => {
    const tok = synth("ghp", "_", "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8");
    const msg = `First ${tok} and second ${tok}.`;
    const found = detectSecrets(msg);
    assert.equal(found.length, 1);
    assert.equal(found[0].ranges.length, 2);
    const out = replaceSecretsWithRefs(msg, [{ value: tok, name: found[0].suggestedName, ranges: found[0].ranges }]);
    assert.equal(out, "First vault:crewbase/github_token and second vault:crewbase/github_token.");
  });

  it("replaces multiple distinct secrets simultaneously by exact offsets and preserves unchecked secrets", () => {
    const k1 = synth("sk", "-proj-", "8Kj2mN9pQ4rS7tU1vW3xY5zA6bC0dE4f9a");
    const k2 = synth("ghp", "_", "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8");
    const msg = `Use ${k1} for LLM and ${k2} for git.`;
    const found = detectSecrets(msg);
    assert.equal(found.length, 2);

    const both = replaceSecretsWithRefs(msg, [
      { value: found[0].value, name: "prod_openai", ranges: found[0].ranges },
      { value: found[1].value, name: "ci_github", ranges: found[1].ranges },
    ]);
    assert.equal(both, "Use vault:crewbase/prod_openai for LLM and vault:crewbase/ci_github for git.");

    const onlyFirst = replaceSecretsWithRefs(msg, [
      { value: found[0].value, name: "prod_openai", ranges: found[0].ranges },
    ]);
    assert.equal(onlyFirst, `Use vault:crewbase/prod_openai for LLM and ${k2} for git.`);
  });

  it("validates, normalizes, and deduplicates Vault names against existing Vault entries", () => {
    assert.equal(isValidSecretName("my_key-1.2@prod"), true);
    assert.equal(isValidSecretName("bad name with space"), false);
    assert.equal(isReservedSecretName("openai"), true);
    assert.equal(isReservedSecretName("provider-magpie"), true);
    assert.equal(isReservedSecretName("slack-bot"), true);
    assert.equal(validateSecretName(""), "empty");
    assert.equal(validateSecretName("bad/name"), "invalid");
    assert.equal(validateSecretName("openai"), "reserved");
    assert.equal(validateSecretName("my_openai_key"), null);

    assert.equal(normalizeSecretName("openai"), "openai_secret");
    assert.equal(normalizeSecretName("provider-foo"), "user_provider-foo");
    assert.equal(uniqueName("github_token", ["crewbase/github_token", "github_token_2"]), "github_token_3");

    const tok = synth("ghp", "_", "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8");
    const found = detectSecrets(`token: ${tok}`, ["crewbase/github_token", "vault:crewbase/github_token_2"]);
    assert.equal(found.length, 1);
    assert.equal(found[0].suggestedName, "github_token_3");

    // uniqueName caps length at 64 chars even when appending _<n> to a long base name
    const longBase = "provider-" + "a".repeat(55);
    const norm = normalizeSecretName(longBase);
    const deduped = uniqueName(norm, [norm]);
    assert.ok(deduped.length <= 64, `expected <= 64 chars, got ${deduped.length}`);
    assert.equal(isValidSecretName(deduped), true);
  });

  it("preserves valid user-entered case and trailing underscores when replacing refs", () => {
    const k1 = synth("sk", "-proj-", "8Kj2mN9pQ4rS7tU1vW3xY5zA6bC0dE4f9a");
    const out = replaceSecretsWithRefs(`key=${k1}`, [{ value: k1, name: "My_Key_" }]);
    assert.equal(out, "key=vault:crewbase/My_Key_");
  });

  it("produces safe masked previews for short and prefixed tokens", () => {
    assert.equal(maskSecret("short"), "••••");
    assert.equal(maskSecret(synth("sk", "-proj-", "8Kj2mN9pQ4rS7tU1vW3xY5zA6bC0dE4f9a")), "sk-proj-…4f9a");
    assert.equal(maskSecret(synth("ghp", "_", "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8")), "ghp_…q7R8");
  });

  it("detects JSON-quoted secret keys, common *_TOKEN names, JSON-escaped PEM keys, and single-dot two-part credentials", () => {
    const jsonApiKey = synth("9f8e7d6c5b4a3210", "fedcba9876543210");
    const botTok = synth("7kLm9nP2qR4sT6uV", "8wX0yZ3aB5cD7eF9");
    const refreshTok = synth("rf9aB2cD4eF6gH8i", "J0kL2mN4oP6qR8sT");
    const sessionTok = synth("st1uV3wX5yZ7aB9c", "D1eF3gH5iJ7kL9mN");
    const twoPart = synth("ak9f8e7d", ".", "3b2a1c9d8e7f6a5b4c3d");
    const escapedPem = [
      synth("-----BEGIN ", "PRIVATE KEY-----"),
      "MIIEowIBAAKCAQEA7V5k9mN2pQ4rS7tU1vW3xY5zA6bC0dE4f9aB1cD2eF3gH4iJ5",
      "kL6mN7oP8qR9sT0uV1wX2yZ3aB4cD5eF6gH7iJ8kL9mN0oP1qR2sT3uV4wX5yZ6A",
      synth("-----END ", "PRIVATE KEY-----"),
    ].join("\\n");

    const jsonDoc = JSON.stringify({
      api_key: jsonApiKey,
      cloudflare_api_token: botTok,
      refresh_token: refreshTok,
      session_token: sessionTok,
      client_secret: twoPart,
    });
    const rawWithPem = `{"private_key": "${escapedPem}\\n"}`;

    const foundJson = detectSecrets(jsonDoc);
    assert.equal(foundJson.length, 5);
    assert.equal(foundJson[0].value, jsonApiKey);
    assert.equal(foundJson[0].suggestedName, "api_key");
    assert.equal(foundJson[1].value, botTok);
    assert.equal(foundJson[1].suggestedName, "cloudflare_api_token");
    assert.equal(foundJson[2].value, refreshTok);
    assert.equal(foundJson[2].suggestedName, "refresh_token");
    assert.equal(foundJson[3].value, sessionTok);
    assert.equal(foundJson[3].suggestedName, "session_token");
    assert.equal(foundJson[4].value, twoPart);
    assert.equal(foundJson[4].suggestedName, "client_secret");

    const foundPem = detectSecrets(rawWithPem);
    assert.equal(foundPem.length, 1);
    assert.equal(foundPem[0].kind, "pem_private_key");
    assert.equal(foundPem[0].value, escapedPem);

    // Non-secret dotted identifiers and paths remain ignored
    assert.deepEqual(detectSecrets("API_KEY=process.env.OPENAI_API_KEY"), []);
    assert.deepEqual(detectSecrets("BOT_TOKEN=myService.getBotTokenValue"), []);
    assert.deepEqual(detectSecrets("SESSION_TOKEN=report.20260101120000"), []);
  });

  it("maintains strict superset invariant: mayContainSecret is true for every positive secretDetect sample", () => {
    const awsSecret = synth("wJalrXUtnFEMI/", "K7MDENG/", "bPxRfiCYz9K3M8pQ2r");
    const genericSecret = synth("9kLm2nO4pQ6r", "S8tU0vW2xY4z");
    const jsonVal = synth("9f8e7d6c5b4a3210", "fedcba9876543210");
    const twoPart = synth("ak9f8e7d", ".", "3b2a1c9d8e7f6a5b4c3d");
    const bearerJwt = [
      "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
      "eyJzdWIiOiIxMjM0NTY3ODkwIn0",
      "dozjgNryP4J3jVmNHl0w5N",
    ].join(".");
    const escapedPem = [
      synth("-----BEGIN ", "PRIVATE KEY-----"),
      "MIIEowIBAAKCAQEA7V5k9mN2pQ4rS7tU1vW3xY5zA6bC0dE4f9aB1cD2eF3gH4iJ5",
      "kL6mN7oP8qR9sT0uV1wX2yZ3aB4cD5eF6gH7iJ8kL9mN0oP1qR2sT3uV4wX5yZ6A",
      synth("-----END ", "PRIVATE KEY-----"),
    ].join("\\n");

    const positiveSamples = [
      `AWS_SECRET_ACCESS_KEY=${awsSecret}`,
      `SECRET_KEY=${genericSecret}`,
      `{"secret_key": "${jsonVal}"}`,
      `{"secret_access_key": "${awsSecret}"}`,
      `{"secretKey": "${jsonVal}"}`,
      `{"api_key": "${jsonVal}"}`,
      `{"client_secret": "${twoPart}"}`,
      `{"password": "${genericSecret}"}`,
      `CLOUDFLARE_API_TOKEN=${genericSecret}`,
      `TELEGRAM_BOT_TOKEN=${genericSecret}`,
      `REFRESH_TOKEN=${genericSecret}`,
      `SESSION_TOKEN=${genericSecret}`,
      `ENCRYPT_KEY=${genericSecret}`,
      `PRIVATE_KEY=${genericSecret}`,
      `Authorization: Bearer ${bearerJwt}`,
      synth("sk", "-proj-", "8Kj2mN9pQ4rS7tU1vW3xY5zA6bC0dE4f9a"),
      synth("sk", "-ant-api03-", "9Lm2nO4pQ6rS8tU0vW2xY4zA6bC8dE0fG2h"),
      synth("ghp", "_", "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8"),
      synth("github", "_pat_", "11ABCDEFG0123456789_aBcDeFgHiJkLmNoPqRsTuVwXyZ0123456789"),
      synth("AKIA", "47CR2N8Q9X5M7K2P"),
      synth("AIza", "SyB9kLmNoPqRsTuVwXyZ0123456789aBcDe"),
      synth("cbd", "_", "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8"),
      ["rk", "live", "51N9kLmNoPqRsTuVwXyZ0123456789"].join("_"),
      ["xoxb", "123456789012", "1234567890123", "aBcDeFgHiJkLmNoPqRsTuVwX"].join("-"),
      `{"private_key": "${escapedPem}\\n"}`,
    ];

    for (const sample of positiveSamples) {
      assert.equal(mayContainSecret(sample), true, `mayContainSecret missed positive sample: ${sample}`);
      assert.ok(detectSecrets(sample).length > 0, `detectSecrets missed positive sample: ${sample}`);
    }
  });
});
