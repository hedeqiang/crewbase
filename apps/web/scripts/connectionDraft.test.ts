import test from "node:test";
import assert from "node:assert/strict";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
const { initialForm, parsedDraft } = await import("../src/components/settings/datasources/connectionDraft.ts");

test("parsing replaces engine-specific data and clears the pasted URI", () => {
  const previous = {
    ...initialForm(null, "mysql"),
    uri: "postgres://db/ledger",
    description: "Orders",
    username: "previous",
    password: "previous",
    url: "http://old",
    csvPath: "previous.csv",
    authType: "apikey",
    defaultLogstore: "previous",
  };
  const result = { ...previous, ...parsedDraft({ driver: "postgres", host: "db", database: "ledger" }, "", "staging") };
  assert.deepEqual(result, {
    ...initialForm(null, "postgres"), host: "db", database: "ledger", name: "ledger", description: "Orders", env: "staging",
  });
});

test("parsed names come from the new target unless the user entered a name", () => {
  const es = { driver: "elasticsearch", url: "https://es.example:9200/base" } as const;
  assert.equal(parsedDraft(es, "", "prod").name, "es.example");
  assert.equal(parsedDraft(es, "Orders", "prod").name, "Orders");
  const sqlite = parsedDraft({ driver: "sqlite", url: "/tmp/ledger.db" }, "", "prod");
  assert.equal(sqlite.name, "ledger");
  assert.equal(sqlite.env, "local");
});

test("parsed ClickHouse endpoints keep the editable host and TLS settings", () => {
  const form = parsedDraft({ driver: "clickhouse", host: "ch", port: 8443, tlsMode: "require" }, "", "warehouse");
  assert.equal(form.url, "");
  assert.equal(form.host, "ch");
  assert.equal(form.port, 8443);
  assert.equal(form.tlsMode, "require");
  assert.equal(form.env, "warehouse");
});
