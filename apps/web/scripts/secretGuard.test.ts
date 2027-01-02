import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();

const {
  prepareSecretGuardItems,
  storeAndReplaceSecrets,
  validateGuardItems,
} = await import("../src/lib/secretGuard.ts");
import type { SecretVaultWriter } from "../src/lib/secretGuard.ts";

describe("secretGuard flow", () => {
  const openaiKey = ["sk", "proj", "8Kj2mN9pQ4rS7tU1vW3xY5zA6bC0dE4f9a"].join("-");
  const githubKey = ["ghp", "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8"].join("_");

  it("prepares editable rows avoiding existing vault key collisions while preserving exact case in existingNames", () => {
    const text = `Use ${openaiKey} and ${githubKey}`;
    const { items, existingNames } = prepareSecretGuardItems(
      text,
      ["crewbase/OpenAI_API_Key", "crewbase/github_token"],
      true,
    );
    assert.equal(items.length, 2);
    assert.equal(items[0].name, "openai_api_key_2");
    assert.equal(items[0].checked, true);
    assert.equal(items[1].name, "github_token_2");
    assert.equal(items[1].checked, true);
    assert.equal(existingNames.has("OpenAI_API_Key"), true);
    assert.equal(existingNames.has("openai_api_key"), false);
    assert.equal(existingNames.has("github_token"), true);
  });

  it("marks items unchecked when vault write is unavailable", () => {
    const { items } = prepareSecretGuardItems(`key: ${openaiKey}`, [], false);
    assert.equal(items.length, 1);
    assert.equal(items[0].checked, false);
  });

  it("validates checked row names for empty, invalid, reserved, and duplicate conflicts", () => {
    const { items } = prepareSecretGuardItems(`a=${openaiKey}\nb=${githubKey}`);

    assert.deepEqual(validateGuardItems(items), {});

    // Empty & reserved
    items[0].name = "";
    items[1].name = "openai";
    assert.deepEqual(validateGuardItems(items), { 0: "empty", 1: "reserved" });

    // Invalid chars
    items[0].name = "bad key name!";
    items[1].name = "valid_key";
    assert.deepEqual(validateGuardItems(items), { 0: "invalid" });

    // Exact-case duplicate across checked items
    items[0].name = "shared_key";
    items[1].name = "shared_key";
    assert.deepEqual(validateGuardItems(items), { 0: "duplicate", 1: "duplicate" });

    // Distinct case or trailing underscore are distinct backend Vault keys
    items[0].name = "my_key";
    items[1].name = "my_key_";
    assert.deepEqual(validateGuardItems(items), {});
    items[1].name = "My_Key";
    assert.deepEqual(validateGuardItems(items), {});

    // Unchecked duplicate does not trigger validation errors
    items[1].name = "my_key";
    items[1].checked = false;
    assert.deepEqual(validateGuardItems(items), {});
  });

  it("stores sibling keys my_key and my_key_ (and mixed-case keys) verbatim without collision", async () => {
    const text = `A=${openaiKey}\nB=${githubKey}`;
    const { items } = prepareSecretGuardItems(text);
    items[0].name = "My_Key";
    items[1].name = "My_Key_";

    const added: Array<[string, string]> = [];
    const writer: SecretVaultWriter = {
      addSecret: async (name, value) => {
        added.push([name, value]);
      },
      replaceSecret: async () => {
        throw new Error("should not replace");
      },
    };

    const res = await storeAndReplaceSecrets(text, items, writer);
    assert.equal(res.ok, true);
    assert.equal(res.storedCount, 2);
    assert.deepEqual(added, [
      ["My_Key", openaiKey],
      ["My_Key_", githubKey],
    ]);
    assert.equal(res.text, "A=vault:crewbase/My_Key\nB=vault:crewbase/My_Key_");
  });

  it("stores checked secrets only, replaces exact spans, and leaves unchecked secrets untouched", async () => {
    const text = `LLM: ${openaiKey}\nGit: ${githubKey}`;
    const { items } = prepareSecretGuardItems(text);
    items[0].name = "prod_openai";
    items[1].checked = false;

    const added: Array<[string, string]> = [];
    const writer: SecretVaultWriter = {
      addSecret: async (name, value) => {
        added.push([name, value]);
      },
      replaceSecret: async () => {
        throw new Error("should not replace");
      },
    };

    const res = await storeAndReplaceSecrets(text, items, writer);
    assert.equal(res.ok, true);
    assert.equal(res.storedCount, 1);
    assert.deepEqual(added, [["prod_openai", openaiKey]]);
    assert.equal(res.text, `LLM: vault:crewbase/prod_openai\nGit: ${githubKey}`);
    assert.equal(res.items[0].saved, true);
    assert.equal(res.items[1].saved, undefined);
  });

  it("replaces an existing vault entry on 409 ONLY when exact name is in overwriteAllowed", async () => {
    const text = `Key: ${openaiKey}`;
    const { items } = prepareSecretGuardItems(text);
    items[0].name = "Existing_Key";

    const replaced: Array<[string, string]> = [];
    const conflictWriter: SecretVaultWriter = {
      addSecret: async () => {
        const err = Object.assign(new Error("a secret named Existing_Key already exists; replace it instead"), {
          status: 409,
        });
        throw err;
      },
      replaceSecret: async (id, value) => {
        replaced.push([id, value]);
      },
    };

    // Unauthorized 409 (not in overwriteAllowed, or wrong case): must NOT call replaceSecret!
    const denied = await storeAndReplaceSecrets(text, items, conflictWriter, {
      overwriteAllowed: new Set(["existing_key"]),
    });
    assert.equal(denied.ok, false);
    assert.equal(denied.storedCount, 0);
    assert.deepEqual(replaced, []);
    assert.match(denied.items[0].error ?? "", /already exists/i);
    assert.equal(denied.text, text);

    // Explicitly authorized (exact case match): calls replaceSecret cleanly.
    const allowed = await storeAndReplaceSecrets(text, items, conflictWriter, {
      overwriteAllowed: new Set(["Existing_Key"]),
    });
    assert.equal(allowed.ok, true);
    assert.equal(allowed.storedCount, 1);
    assert.deepEqual(replaced, [["crewbase/Existing_Key", openaiKey]]);
    assert.equal(allowed.text, "Key: vault:crewbase/Existing_Key");
  });

  it("halts without sending on partial failure and retries only the failed secret cleanly", async () => {
    const text = `First: ${openaiKey}\nSecond: ${githubKey}`;
    const { items } = prepareSecretGuardItems(text);
    let failSecond = true;
    const calls: string[] = [];

    const writer: SecretVaultWriter = {
      addSecret: async (name) => {
        calls.push(name);
        if (name === "github_token" && failSecond) {
          throw new Error("vault locked");
        }
      },
      replaceSecret: async () => {},
    };

    const firstAttempt = await storeAndReplaceSecrets(text, items, writer);
    assert.equal(firstAttempt.ok, false);
    assert.equal(firstAttempt.storedCount, 1);
    assert.equal(firstAttempt.error, "vault locked");
    assert.equal(firstAttempt.items[0].saved, true);
    assert.equal(firstAttempt.items[1].saved, undefined);
    assert.equal(firstAttempt.items[1].error, "vault locked");
    // Item 1 replaced in partial text while item 2 remains unreplaced (caller must NOT auto-send).
    assert.equal(firstAttempt.text, `First: vault:crewbase/openai_api_key\nSecond: ${githubKey}`);

    // Retry after fixing failure: item 1 is skipped (not written twice), item 2 succeeds,
    // and replacing against original `text` replaces BOTH secrets at exact original offsets.
    failSecond = false;
    const secondAttempt = await storeAndReplaceSecrets(text, firstAttempt.items, writer);
    assert.equal(secondAttempt.ok, true);
    assert.equal(secondAttempt.storedCount, 1);
    assert.deepEqual(calls, ["openai_api_key", "github_token", "github_token"]);
    assert.equal(
      secondAttempt.text,
      "First: vault:crewbase/openai_api_key\nSecond: vault:crewbase/github_token",
    );
  });
});
