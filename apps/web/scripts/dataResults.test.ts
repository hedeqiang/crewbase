import test from "node:test";
import assert from "node:assert/strict";
import type { Step } from "../src/projection.ts";
import { enableTsResolve } from "./test-resolve.mjs";

enableTsResolve();
const { extractDsResult, turnDataResults, resultWarning, resultRowsLabel, isLogResult, queryTitle, matchesQuery } = await import("../src/lib/dataResults.ts");
const { projectLogs, filterLogs, isCollectionField } = await import("../src/lib/logEntries.ts");
const { selectRows, resultCSV, resultPage, numericColumns, displayCell } = await import("../src/lib/resultRows.ts");
const { jsonSelection } = await import("../src/lib/resultJSON.ts");
const { loadLang } = await import("../src/i18n.ts");

const step = (id: string, data: object, isError = false): Step => ({
  call: { id, name: "ds_query", args: {} },
  result: { callId: id, content: JSON.stringify(data), isError },
  time: "",
});

const count = { columns: [{ name: "cnt" }], rows: [[42]], rowCount: 1, query: "SELECT count(*) AS cnt" };

test("one answer keeps ordered, distinct query results across separate runs of steps", () => {
  const other = step("other", count);
  other.call.name = "ds_list";
  const broken = step("broken", count);
  broken.result!.content = "{";
  const cards = turnDataResults([
    { k: "steps", id: "a", steps: [step("first", count), step("error", count, true), other] },
    { k: "steps", id: "b", steps: [broken, step("second", { ...count, truncated: true })] },
  ]);
  assert.deepEqual(cards.map((c) => c.id), ["first", "second"]);
  assert.equal(cards[1].res.truncated, true);
});

test("legacy zero-row queries remain inspectable without treating missing data as an empty result", () => {
  const empty = { ...count, rows: null, rowCount: 0 };
  assert.deepEqual(extractDsResult(step("empty", empty)), { ...empty, rows: [] });
  const noHits = { ...empty, driver: "elasticsearch", columns: null, index: "events" };
  assert.deepEqual(extractDsResult(step("es", noHits)), { ...noHits, columns: [], rows: [] });
  assert.equal(extractDsResult(step("bad", { ...count, rows: null })), null);
  assert.equal(extractDsResult(step("incomplete", { rows: [] })), null);
});

test("saved SLS warnings distinguish a log sample, a SQL limit, and a partial scan", async () => {
  await loadLang("zh");
  assert.match(resultWarning("Showing latest 5 logs. Append '| SELECT ...' for exact SLS SQL aggregation."), /5 条日志/);
  assert.match(resultWarning("SLS returns at most 100 rows for SQL without a LIMIT clause; add LIMIT n to get more."), /100 行/);
  assert.match(resultWarning("SLS reported progress Incomplete (partial shard scan). Narrow the time window or re-run for complete results."), /分片/);
  assert.equal(resultWarning("Another warning"), "Another warning");
  const window = 'between 2026-12-23 19:12:40 and 2026-12-23 20:12:40 (UTC+08:00) in Logstore "app"';
  for (const [english, want] of [
    [`No logs matched ${window}. This is not proof the log does not exist: widen the window (e.g. from: "-24h") before concluding.`, /没有匹配的日志/],
    [`No logs matched in the last 1 hour, the default window, ${window}. This is not proof the log does not exist.`, /没有匹配的日志/],
    [`The statistics are empty or zero: probably no log matched the search part ${window}. Before reporting zero, check that …`, /统计结果为空或 0/],
  ] as const) {
    const shown = resultWarning(english);
    assert.match(shown, want);
    assert.match(shown, /2026-12-23 19:12:40 至 2026-12-23 20:12:40，Logstore「app」/);
  }
  assert.match(resultWarning("Result truncated at 500 rows. Use SQL aggregation (SUM/COUNT/GROUP BY) instead of summing a truncated sample."), /500 行/);
  assert.match(resultWarning("Result truncated at 500 of 900 rows. Aggregate in the SQL (count, sum, GROUP BY) instead of summing a truncated sample."), /500 行/);
});

test("log times are labelled with the zone the server wrote them in", () => {
  const zone = (type?: string) => projectLogs([{ name: "__time__", type }, { name: "msg" }], [["2026-12-23 20:12:36", "x"]]).zone;
  assert.equal(zone("datetime UTC+08:00"), "UTC+08:00");
  assert.equal(zone("datetime UTC-03:30"), "UTC-03:30");
  assert.equal(zone("datetime UTC+00:00"), "UTC");
  assert.equal(zone(), "UTC");
});

test("query errors are explained in the interface language", async () => {
  await loadLang("zh");
  const { formatQueryError } = await import("../src/components/settings/datasources/util.ts");
  for (const [raw, want, action] of [
    ['statement starting with "SELEC" is blocked: only read-only queries are permitted', /以「SELEC」开头/],
    ["multiple SQL statements are not allowed; run one read-only query at a time", /多条 SQL/],
    ['keyword "DELETE" is blocked in read-only mode', /DELETE/],
    ['SLS analytic SQL blocked: access to "payment" is denied by data source policy', /「payment」已被权限策略禁用/, "schema"],
    ["query cannot be verified against this data source's table access policy (x); simplify the FROM clause or reference tables directly", /已按权限策略拦截/, "security"],
    ["SLS GetLogsV2 HTTP 404: LogStoreNotExist: logstore a does not exist. Logstores with a similar name in this Project: app, app-2", /名称相近的有：app, app-2$/],
    ['SLS GetLogsV2 HTTP 404: LogStoreNotExist: logstore a does not exist. ds_list_targets with kind "logstores" lists the names', /请检查名称/],
    ['key (content) is not config. "content" has no field index in Logstore "app", so it cannot be searched as "content: value". Search …', /字段「content」在 Logstore「app」/],
    ["connection refused", /^connection refused$/],
  ] as const) {
    const got = formatQueryError(raw);
    assert.match(got.message, want);
    assert.equal(got.action, action);
  }
});

test("a trimmed preview labels the rows available to the browser separately from the query count", async () => {
  await loadLang("zh");
  const preview = extractDsResult(step("preview", { ...count, rows: Array(60).fill([1]), rowCount: 500, truncated: true }))!;
  assert.equal(resultRowsLabel(preview), "预览 60 / 500 行");
  assert.match(resultWarning("Inline JSON preview trimmed to 60 of 500 rows; use aggregation or export_file for full rows."), /CSV.*60.*500/);
  assert.equal(resultRowsLabel(extractDsResult(step("all", count))!), "1 行");
});

test("query titles support tool argument encodings and search metadata without searching row contents", async () => {
  await loadLang("zh");
  const first = step("first", count);
  first.call.args = { title: "  今日\n订单  " };
  const second = step("second", count);
  second.call.args = JSON.stringify({ title: "Yesterday" });
  const [a, b, legacy] = turnDataResults([{ k: "steps", id: "a", steps: [first, second, step("old", count)] }]);
  assert.equal(queryTitle(a), "今日 订单");
  assert.equal(queryTitle(b), "Yesterday");
  assert.equal(queryTitle(legacy), "数量统计");
  assert(matchesQuery(a, "今日"));
  assert(matchesQuery(b, "yesterday"));
  assert(matchesQuery(legacy, " COUNT(*) "));
  assert(!matchesQuery(legacy, "42"));
});

test("filtering and numeric sorting precede preview and pagination, without reordering cached rows", () => {
  const rows = Array.from({ length: 125 }, (_, i) => [i + 1, i === 124 ? { name: "Unique" } : "other"]);
  const sorted = selectRows(rows, { filter: "", sortCol: 0, ascending: false });
  assert.equal(rows[0][0], 1);
  assert.equal(sorted[0][0], 125);
  const matches = selectRows(rows, { filter: " UNIQUE ", sortCol: 0, ascending: false });
  assert.deepEqual(matches, [rows[124]]);
  assert.deepEqual(resultPage(matches, 6, 20), { rows: matches, page: 0, start: 0 });
  assert.deepEqual(resultPage([], 1, 100), { rows: [], page: 0, start: 0 });
  assert.deepEqual(resultPage(sorted, 1, 100).rows, sorted.slice(100));
  assert.deepEqual(resultPage(sorted, 6, 20).rows, sorted.slice(120));
  assert.equal(resultPage(sorted, -1, 20).page, 0);
  assert.equal(resultCSV([{ name: "n" }], sorted).split("\r\n").length, 126);
  assert.equal(resultCSV([{ name: "n" }], matches), "n\r\n125");
});

test("CSV quotes delimiters, nested values, line breaks and missing cells", () => {
  assert.equal(resultCSV([{ name: "a,b" }, { name: "extra" }], [['a"b\nc', null], [{ x: 4 }], ["x\ry"]]),
    '"a,b",extra\r\n"a""b\nc",\r\n"{""x"":4}",\r\n"x\ry",');
});

test("the table accepts raw numbers and the same formatted text shown in its cells", () => {
  const rows = [[-1200000.25], ["1,200,000.2"], [42]];
  for (const filter of ["-1200000.25", "-1,200,000.25", displayCell(rows[0][0])]) {
    assert.deepEqual(selectRows(rows, { filter, sortCol: -1, ascending: true }), [rows[0]]);
  }
});

test("JSON copy includes the complete filtered selection and preserves duplicate SQL fields", () => {
  const columns = ["id", "id", "id_2", "id"].map((name) => ({ name }));
  const rows = Array.from({ length: 103 }, (_, i) => [i, i + 1, null, "masked"]);
  const json = jsonSelection(columns, rows, null);
  const all = JSON.parse(json.text());
  assert.equal(all.length, 103);
  assert.deepEqual(all[0], { id: 0, id_3: 1, id_2: null, id_4: "masked" });
  assert.deepEqual(JSON.parse(json.text(resultPage(rows, 1, 100).rows)), all.slice(100));
});

test("JSON view and copy agree on log metadata, mixed batches and large integer IDs", () => {
  const columns = [{ name: "content" }, { name: "__source__" }];
  const rows = [['{"id":9007199254740993}', "collector"], ["plain text", "collector"]];
  const logs = projectLogs(columns, rows);
  const json = jsonSelection(columns, rows, logs);
  assert.equal(json.bodies, false);
  const first = rows.slice(0, 1);
  assert.deepEqual(JSON.parse(json.text(first)), [{ content: first[0][0], __source__: "collector" }]);
  assert.equal(jsonSelection(columns, first, logs, true).text(), json.text(first));
  assert.equal(jsonSelection(columns, first, logs).text().replaceAll(/\s/g, ""), '[{"id":9007199254740993}]');
});

test("missing cells sort last in either direction and mixed columns do not become metrics", () => {
  const rows = [[null, "n/a"], [2, 3], [10, 2]];
  for (const ascending of [true, false]) {
    assert.deepEqual(selectRows(rows, { sortCol: 0, ascending, filter: "" }).map((r) => r[0]), ascending ? [2, 10, null] : [10, 2, null]);
  }
  const result = extractDsResult(step("a", { columns: [{ name: "latency" }, { name: "status" }], rows }))!;
  assert.deepEqual(numericColumns(result), [0]);
});

const logColumns = ["__time__", "__tag__:__pack_id__", "__tag__:__path__", "__tag__:__receive_time__", "content", "__source__"].map((name) => ({ name }));

test("only raw SLS queries use the log view, including quoted pipes in search expressions", () => {
  const result = extractDsResult(step("raw", { ...count, columns: logColumns, driver: "aliyun_sls", query: '"one|two"' }))!;
  assert(isLogResult(result));
  assert(!isLogResult({ ...result, driver: "sqlite" }));
  assert(!isLogResult({ ...result, query: '"one|two" | SELECT __time__, content, __source__' }));
  assert(!isLogResult({ ...result, query: "* | WITH c AS (SELECT *) SELECT * FROM c" }));
  assert(isCollectionField("__tag__:__path__"));
  assert(isCollectionField("__tag__:__pack_id__"));
  assert(isCollectionField("__source__"));
  assert(!isCollectionField("path"));
  assert(!isCollectionField("source"));
});

test("log messages skip the formatter header, retain full source text and never infer severity from stack frames", () => {
  const day = "2025-12-01";
  const time = day + " 05:10:00";
  const body = time + " | ERROR  |  trace-id | n/a | 3 days | api.client:process:80 - Request timed out: ***";
  const rows = [body, "    raise RuntimeError('error')", "INFO: no error", "raw payload", ""]
    .map((line) => [time, "pack", "file", "receive", line, "host"]);
  const logs = projectLogs(logColumns, rows);
  assert.equal(logs.day, day);
  assert.equal(logs.labelled, 2);
  assert.deepEqual(logs.byRow.get(rows[0]), { body: 4, level: "ERROR", message: "Request timed out: ***", raw: body, time });
  assert.equal(logs.byRow.get(rows[1])?.message, rows[1][4]);
  assert.equal(logs.byRow.get(rows[2])?.level, "INFO");
  assert.deepEqual(filterLogs(rows, logs, "ERROR"), [rows[0]]);
  assert.deepEqual(filterLogs(rows, logs, "labelled"), [rows[0], rows[2]]);
  assert.deepEqual(filterLogs(rows, logs, "unlabelled"), [rows[1], rows[3], rows[4]]);
  assert.equal(filterLogs(rows, logs, ""), rows);
  assert.equal(JSON.stringify(logs.byRow.get(rows[0])).includes("pack"), false);
  assert.equal(resultCSV(logColumns, filterLogs(rows, logs, "ERROR")).split("\r\n")[1], rows[0].join(","));
});

test("traceback locals and ordinary words are not log level declarations", () => {
  const rows = ["    error = TimeoutError()", "ERROR = 3", "error rate decreased", "Error correcting code", "[error] retry", "level=warn retry", "ERROR retry"].map((line) => [line]);
  const logs = projectLogs([{ name: "content" }], rows);
  assert.deepEqual(filterLogs(rows, logs, "unlabelled"), rows.slice(0, 4));
  assert.deepEqual(filterLogs(rows, logs, "ERROR"), [rows[4], rows[6]]);
  assert.deepEqual(filterLogs(rows, logs, "WARN"), [rows[5]]);
});

test("structured and unstructured logs keep the original data, business paths and dates", () => {
  const columns = ["__time__", "severity", "message", "path", "__tag__:__path__"].map((name) => ({ name }));
  const rows = [
    ["2025-11-01 10:00:00", "warning", '{"msg":"Retrying","level":"info"}', "/pay", "/file.log"],
    ["2025-11-02 10:00:00", null, null, "/check", "/file.log"],
    ["2025-11-02 10:01:00", null, "{broken}", null, "/file.log"],
  ];
  const logs = projectLogs(columns, rows);
  assert.equal(logs.day, "");
  assert.equal(logs.byRow.get(rows[0])?.level, "WARN");
  assert.equal(logs.byRow.get(rows[0])?.message, "Retrying");
  assert.equal(logs.byRow.get(rows[1])?.message, "path=/check");
  assert.equal(logs.byRow.get(rows[2])?.message, "{broken}");
});

test("HTTP summaries distinguish SLS metadata from request paths and filter status separately from level", () => {
  const columns = ["__time__", "_pod_name_", "_time_", "content"].map((name) => ({ name }));
  const rows = [
    { method: "GET", status: 401, path: "/api/orders?page=2", level: "warn", msg: "request", error_message: "Denied", request: { page: 2 } },
    { method: "post", statusCode: "502", path: "/api/pay", level: "error" },
    { method: "GET", status: 200, path: "/api/orders", level: "info" },
    { status: 400, path: "/var/file", msg: "not HTTP" },
  ].map((body) => ["2026-12-14 00:00:00", "pod", "ignored", JSON.stringify(body)]);
  const logs = projectLogs(columns, rows);
  assert(isCollectionField("_pod_name_"));
  assert(isCollectionField("_time_"));
  assert(!isCollectionField("path"));
  assert.deepEqual(logs.byRow.get(rows[0])?.http, { method: "GET", path: "/api/orders", status: 401, error: "Denied" });
  assert.equal(logs.byRow.get(rows[0])?.raw, rows[0][3]);
  assert.equal(logs.byRow.get(rows[3])?.http, undefined);
  assert.deepEqual(logs.httpCounts, { 4: 1, 5: 1 });
  assert.deepEqual(filterLogs(rows, logs, "", 4), [rows[0]]);
  assert.deepEqual(filterLogs(rows, logs, "ERROR", 4), []);
  assert.deepEqual(filterLogs(rows, logs, "ERROR", 5), [rows[1]]);
  assert.equal(logs.byRow.get(rows[1])?.http?.method, "POST");
});

test("log JSON formatting keeps exact numeric tokens, escaped strings, nested fields and duplicate keys", async () => {
  const { formatLogJSON } = await import("../src/lib/logJSON.ts");
  const raw = '{"amount":0.0000000000000012300,"id":9999999999999999999,"id":4e+11,"request":{"query":[{},[],{"value":"[a,b]:c"}]},"response":null}';
  const doc = formatLogJSON(raw)!;
  assert(doc.pretty.includes('"id": 9999999999999999999'));
  assert(doc.pretty.includes('"amount": 0.0000000000000012300'));
  assert.equal(doc.fields[2].source, "4e+11");
  assert.equal(doc.fields[3].source, '{"query":[{},[],{"value":"[a,b]:c"}]}');
  assert.equal(doc.fields[4].source, "null");
  assert.deepEqual(JSON.parse(doc.pretty), JSON.parse(raw));
  const key = 'punctuation:,"\\\n[]';
  const escaped = JSON.stringify({ [key]: ['quoted "text", brackets [ ]', "<b>"] });
  assert.equal(formatLogJSON(escaped)?.fields[0].key, key);
  assert.deepEqual(JSON.parse(formatLogJSON(escaped)!.pretty), JSON.parse(escaped));
  assert.equal(formatLogJSON("[]")?.pretty, "[]");
  assert.equal(formatLogJSON("[{},[]]")?.pretty, "[\n  {},\n  []\n]");
  assert.equal(formatLogJSON("plain log"), null);
  assert.equal(formatLogJSON("{broken}"), null);
  assert.equal(formatLogJSON("[".repeat(100) + "]".repeat(100)), null);
});

test("query navigation keeps original ordinals within a non-contiguous search", async () => {
  const { querySelection } = await import("../src/lib/dataResults.ts");
  const steps = ["a", "b", "c", "d"].map((id) => step(id, { ...count, index: id === "a" || id === "d" ? "match" : "other" }));
  const cards = turnDataResults([{ k: "steps", id: "a", steps }]);
  const first = querySelection(cards, "b", "MATCH");
  assert.deepEqual(first.matches.map((entry) => entry.index), [0, 3]);
  assert.equal(first.current.card.id, "a");
  const next = querySelection(cards, first.matches[first.position + 1].card.id, "match");
  assert.equal(next.current.card.id, "d");
  assert.equal(next.position, 1);
  assert.equal(querySelection(cards, "d", "nothing").current, undefined);
  assert.equal(querySelection(cards, "d", "nothing").position, -1);
  assert.equal(querySelection(cards, "d", "").position, 3);
});

test("failed requests include HTTP failures at any severity and explicit error levels", () => {
  const rows = [
    '{"level":"warn","method":"GET","status":401,"path":"/resource"}',
    '{"level":"info","method":"POST","status":503,"path":"/resource"}',
    "ERROR failed", "FATAL failure", "CRITICAL failure", "WARN retry",
    '{"level":"info","method":"GET","status":200,"path":"/resource"}',
    "INFO success with no error",
  ].map((line) => [line]);
  const logs = projectLogs([{ name: "content" }], rows);
  assert.deepEqual(filterLogs(rows, logs, "", null, true), rows.slice(0, 5));
  assert.deepEqual(filterLogs(rows, logs, "WARN", null, true), [rows[0]]);
  assert.deepEqual(filterLogs(rows, logs, "", 5, true), [rows[1]]);
});

test("ID searches compare only the selected field and never round large numeric IDs", async () => {
  const { hasResultFilters, initialOptions, clearFilters } = await import("../src/lib/resultRows.ts");
  const rows = [
    '{"request_id":9999999999999999999}',
    '{"request_id":9999999999999999998}',
    '{"request_id":"abc"}',
    '{"request_id":"abc1"}',
    '{"trace_id":"abc","data":{"request_id":"abc"}}',
    "abc",
  ].map((line) => [line]);
  const logs = projectLogs([{ name: "content" }], rows);
  const trace = { key: "request_id", value: "9999999999999999999" };
  assert.deepEqual(filterLogs(rows, logs, "", null, false, trace), [rows[0]]);
  assert.deepEqual(filterLogs(rows, logs, "", null, false, { ...trace, value: "abc" }), [rows[2]]);
  assert(hasResultFilters({ ...initialOptions, trace }));
  assert(hasResultFilters({ ...initialOptions, issuesOnly: true }));
  assert(!hasResultFilters({ ...initialOptions, trace, ...clearFilters }));
});

test("playground compares the executed inputs for each driver and starts SLS on an allowed logstore", async () => {
  const { queryInputs, inputsChanged, sampleQueryFor, inspectQueryFor } = await import("../src/components/settings/datasources/util.ts");
  const draft = { query: "  * ", index: " selected ", from: "-6h", explain: true };
  const sent = queryInputs("aliyun_sls", draft);
  assert.deepEqual(sent, { query: "*", index: "selected", from: "-6h", explain: false });
  for (const patch of [{ index: "different" }, { query: "ERROR" }, { from: "-15m" }]) {
    assert(inputsChanged(sent, queryInputs("aliyun_sls", { ...draft, ...patch })));
  }
  assert(!inputsChanged(sent, queryInputs("aliyun_sls", { ...draft, explain: false })));
  const sql = queryInputs("postgres", draft);
  assert(!inputsChanged(sql, queryInputs("postgres", { ...draft, index: "", from: "" })));
  assert(inputsChanged(sql, queryInputs("postgres", { ...draft, explain: false })));
  const ds = { driver: "aliyun_sls", denyTables: ["blocked"] };
  const schema = { tables: [{ name: "blocked" }, { name: "selected" }] };
  assert.deepEqual(sampleQueryFor(ds, schema), inspectQueryFor(ds, "selected"));
  assert.equal(sampleQueryFor({ ...ds, defaultLogstore: "app" }, schema).index, "app");
  assert.equal(sampleQueryFor({ ...ds, defaultLogstore: "manual" }, null).index, "manual");
  assert.equal(sampleQueryFor({ ...ds, defaultLogstore: "blocked" }, schema).index, "selected");
  assert.deepEqual(sampleQueryFor(ds, { tables: [schema.tables[0]] }), { index: "", query: "*" });
});

test("edits made while a query runs cannot relabel the response or lose a newer result", async (ctx) => {
  const { DataSourcesAPI } = await import("../src/api.ts");
  const { getDraft, patchDraft, runPlayground } = await import("../src/components/settings/datasources/usePlayground.ts");
  const ds = { id: "query-snapshot", driver: "aliyun_sls" };
  const first = Promise.withResolvers();
  const second = Promise.withResolvers();
  const latest = Promise.withResolvers();
  const pending = [first, second, latest];
  const query = ctx.mock.method(DataSourcesAPI, "query", () => pending.shift()!.promise);

  patchDraft(ds.id, { index: "events", from: "-6h", query: "ERROR" });
  const request = runPlayground(ds, { query: "*", issues: true });
  patchDraft(ds.id, { index: "another", from: "-1h", query: "WARN" });
  first.resolve({ ...count, resultId: "first" });
  await request;
  const draft = getDraft(ds.id);
  assert.equal(draft.index, "another");
  assert.equal(draft.query, "WARN");
  assert.equal(draft.from, "-1h");
  assert.equal(draft.lastRun?.issues, true);
  assert.deepEqual(draft.lastRun?.inputs, { query: "*", index: "events", from: "-6h", explain: false });
  assert.deepEqual(query.mock.calls[0].arguments, [ds.id, { ...draft.lastRun?.inputs, to: "now" }]);

  const earlier = runPlayground(ds);
  const newer = runPlayground(ds, { query: "*", index: "newest" });
  latest.resolve({ ...count, resultId: "newest" });
  await newer;
  second.reject(new Error("late failure"));
  await earlier;
  assert.equal(getDraft(ds.id).err, "");
  assert.equal(getDraft(ds.id).result?.resultId, "newest");
  assert.equal(getDraft(ds.id).lastRun?.inputs.index, "newest");
  assert.equal(getDraft(ds.id).lastRun?.issues, false);
  assert.equal(getDraft(ds.id).running, false);
});

test("choosing a SQL table updates automatic previews while preserving hand-written statements", async () => {
  const { inspectQueryFor, sqlTablePick, sampleQueryFor } = await import("../src/components/settings/datasources/util.ts");
  for (const driver of ["mysql", "postgres", "sqlite", "clickhouse"]) {
    const ds = { driver, denyTables: ["internal"] };
    const schema = { tables: [{ name: "internal" }, { name: "assets" }, { name: "networks" }] };
    const first = sqlTablePick(ds, { query: "" }, "assets", schema);
    assert.equal(first.query, sampleQueryFor(ds, schema).query);
    const next = sqlTablePick(ds, first, "networks", schema);
    assert.equal(next.query, inspectQueryFor(ds, "networks").query);
    assert.equal(next.table, "networks");
    const custom = "SELECT network FROM networks LIMIT 8";
    assert.deepEqual(sqlTablePick(ds, { ...next, query: custom }, "assets", schema), { table: "assets", query: custom });
    assert(!sampleQueryFor(ds, { tables: [schema.tables[0]] }).query.includes("internal"));
  }
});

test("SQL numeric strings retain exact ordering, labels and CSV digits without retyping VARCHAR", async () => {
  const { displayCell } = await import("../src/lib/resultRows.ts");
  const amounts = ["-1.000000000000000002", "-1.000000000000000001", -1, 0, 1e-18, "0.00000000000000000100000000000000001",
    "1.000000000000000001", "1.000000000000000002", 2, 10, "9007199254740992", "9007199254740993"];
  const rows = [...amounts].reverse().map((v) => [v, String(v), String(v), String(v)]);
  const columns = [
    { name: "amount", type: "DECIMAL(30,18)" }, { name: "asset", type: "VARCHAR" },
    { name: "sum", type: "NUMERIC" }, { name: "rate", type: "NUMERIC" },
  ];
  const numeric = numericColumns({ rows, columns });
  assert.deepEqual(numeric, [0, 2, 3]);
  const sorted = selectRows(rows, { sortCol: 0, ascending: true, filter: "" }, numeric);
  assert.deepEqual(sorted.map((r) => r[0]), amounts);
  assert.deepEqual(selectRows(sorted, { sortCol: 0, ascending: false, filter: "" }, numeric), rows);
  assert.equal(displayCell(amounts[7]), "1.000000000000000002");
  assert(resultCSV(columns, rows).includes("9007199254740993"));
  assert.deepEqual(numericColumns({ columns: [{ name: "id", type: "UNSIGNED BIGINT" }], rows: [["18446744073709551615"]] }), [0]);
});

test("timestamped Java logs surface severity and business text while retaining the complete header for exact tracing", () => {
  const prefix = "2026-01-02 03:04:05 [,] [service] [worker-1] ";
  const rows = [
    [prefix + "INFO  org.example.Work - traceId:tx-13 spanId:abc processed"],
    [prefix + "ERROR org.example.Work - traceId:tx-13 spanId:def failed\n  at task.run"],
    [prefix + "WARN  org.example.Work - traceId:tx-130 spanId:ghi retry"],
    ['{"traceId":"tx-13","level":"info","message":"received"}'],
    ["[note] [service] [worker] ERROR ordinary text"],
  ];
  const logs = projectLogs([{ name: "content" }], rows);
  assert.equal(logs.byRow.get(rows[0])?.message, "processed");
  assert.equal(logs.byRow.get(rows[1])?.message, "failed\n  at task.run");
  assert.equal(logs.byRow.get(rows[1])?.raw, rows[1][0]);
  assert.equal(logs.byRow.get(rows[4])?.level, "");
  assert.deepEqual(filterLogs(rows, logs, "", null, true), [rows[1]]);
  assert.deepEqual(filterLogs(rows, logs, "", null, false, { key: "traceId", value: "tx-13" }), [rows[0], rows[1], rows[3]]);
});

test("an access change clears only that source's result and pending reply, preserving the editor", async (ctx) => {
  const { DataSourcesAPI } = await import("../src/api.ts");
  const { clearPlaygroundResult, getDraft, patchDraft, runPlayground } = await import("../src/components/settings/datasources/usePlayground.ts");
  const ds = { id: "access-change", driver: "sqlite" };
  const pending = Promise.withResolvers();
  ctx.mock.method(DataSourcesAPI, "query", () => pending.promise);
  const query = "SELECT phone FROM contacts";
  patchDraft(ds.id, { query, result: count });
  patchDraft("unaffected", { result: count });
  const run = runPlayground(ds);
  clearPlaygroundResult(ds.id);
  assert.equal(getDraft(ds.id).result, null);
  assert.equal(getDraft(ds.id).running, false);
  pending.resolve({ ...count, resultId: "old" });
  await run;
  assert.equal(getDraft(ds.id).result, null);
  assert.equal(getDraft(ds.id).lastRun, undefined);
  assert.equal(getDraft(ds.id).query, query);
  assert.equal(getDraft("unaffected").result, count);
});

test("SLS scopes are per query and a project switch invalidates the old store and pending response", async (ctx) => {
  const { DataSourcesAPI } = await import("../src/api.ts");
  const { getDraft, patchDraft, runPlayground, switchQueryTarget } = await import("../src/components/settings/datasources/usePlayground.ts");
  const { queryInputs, inputsChanged } = await import("../src/components/settings/datasources/util.ts");
  const ds = { id: "scoped-sls", driver: "aliyun_sls", database: "alpha", defaultLogstore: "logs" };
  const pending = Promise.withResolvers();
  const query = ctx.mock.method(DataSourcesAPI, "query", () => pending.promise);
  patchDraft(ds.id, { query: "ERROR", from: "-15m", index: "logs" });
  const first = runPlayground(ds);
  assert.equal(query.mock.calls[0].arguments[1].project, "alpha");
  switchQueryTarget(ds, { project: "beta" });
  const changed = getDraft(ds.id);
  assert.equal(changed.index, "");
  assert.equal(changed.query, "ERROR");
  assert.equal(changed.from, "-15m");
  assert.equal(changed.running, false);
  await runPlayground(ds);
  assert.equal(query.mock.callCount(), 1);
  pending.resolve({ ...count, resultId: "old", project: "alpha" });
  await first;
  assert.equal(getDraft(ds.id).result, null);
  patchDraft(ds.id, { index: "logs" });
  const b = queryInputs("aliyun_sls", getDraft(ds.id));
  assert.equal(b.project, "beta");
  assert(inputsChanged(b, { ...b, project: "alpha" }));
  assert.equal(queryInputs("elasticsearch", b).project, undefined);
  await runPlayground(ds, { query: "*", issues: true });
  assert.equal(query.mock.calls[1].arguments[1].project, "beta");
  assert.equal(getDraft(ds.id).lastRun?.inputs.project, "beta");
  await runPlayground(ds, { project: "alpha" });
  assert.equal(query.mock.callCount(), 2);
  await runPlayground(ds, { project: "alpha", index: "saved", query: "*" });
  assert.equal(getDraft(ds.id).project, "alpha");
  assert.equal(query.mock.calls[2].arguments[1].index, "saved");
});

test("database and index switches invalidate pending runs without overwriting hand-written SQL", async (ctx) => {
  const { DataSourcesAPI } = await import("../src/api.ts");
  const { getDraft, patchDraft, runPlayground, switchQueryTarget } = await import("../src/components/settings/datasources/usePlayground.ts");
  const { queryInputs, inputsChanged } = await import("../src/components/settings/datasources/util.ts");
  const pending = Promise.withResolvers();
  const query = ctx.mock.method(DataSourcesAPI, "query", () => pending.promise);
  for (const driver of ["mysql", "postgres", "clickhouse"]) {
    const ds = { id: "db-" + driver, driver, database: "orders" };
    patchDraft(ds.id, { query: "SELECT 42", table: "users", explain: true });
    const first = runPlayground(ds);
    assert.equal(query.mock.calls.at(-1).arguments[1].database, "orders");
    switchQueryTarget(ds, { database: "ledger" });
    pending.resolve({ ...count, database: "orders" });
    await first;
    const draft = getDraft(ds.id);
    assert.equal(draft.table, undefined);
    assert.equal(draft.result, null);
    assert.equal(draft.query, "SELECT 42");
    assert.equal(draft.explain, true);
    const next = queryInputs(driver, draft);
    assert(inputsChanged(next, { ...next, database: "orders" }));
    assert.equal(queryInputs("sqlite", draft).database, undefined);
    await runPlayground(ds);
    assert.equal(query.mock.calls.at(-1).arguments[1].database, "ledger");
    assert.equal(ds.database, "orders");
    const { inspectQueryFor } = await import("../src/components/settings/datasources/util.ts");
    patchDraft(ds.id, { database: "orders", query: inspectQueryFor(ds, "old_table").query, table: "old_table" });
    switchQueryTarget(ds, { database: "ledger" });
    assert(!getDraft(ds.id).query.includes("old_table"));
    assert.equal(getDraft(ds.id).table, undefined);
  }
  const es = { id: "es-target", driver: "elasticsearch" };
  patchDraft(es.id, { query: "{}", index: "logs" });
  switchQueryTarget(es, { index: "" });
  const before = query.mock.callCount();
  await runPlayground(es);
  assert.equal(query.mock.callCount(), before);
  switchQueryTarget(es, { index: "logs-*" });
  await runPlayground(es);
  assert.equal(query.mock.calls.at(-1).arguments[1].index, "logs-*");
});

test("catalog suggestions only rank currently visible targets and keep per-scope preferences isolated", async () => {
  const { catalogKey, rankTargets, updateTargets } = await import("../src/components/settings/datasources/catalog.ts");
  const req = { sourceId: "sql", kind: "tables", database: "orders" };
  assert.notEqual(catalogKey(req), catalogKey({ ...req, database: "ledger" }));
  assert.notEqual(catalogKey(req), catalogKey({ ...req, schema: "other" }));
  const favorite = updateTargets({ favorites: [], recent: [] }, "transfers", "favorite");
  const prefs = updateTargets(updateTargets(favorite, "other", "recent"), "deposits", "recent");
  assert.deepEqual(rankTargets(["archives", "deposits", "transfers", "other"], prefs), ["transfers", "deposits", "other", "archives"]);
  assert.deepEqual(rankTargets(["deposits"], prefs), ["deposits"]);
  assert.deepEqual(updateTargets(favorite, "transfers", "favorite").favorites, []);
});

test("a table picked from the catalog is quoted as an identifier and keeps custom statements intact", async () => {
  const { inspectQueryFor, sqlTablePick } = await import("../src/components/settings/datasources/util.ts");
  assert.match(inspectQueryFor({driver:"postgres"}, 'sales.order"history').query, /FROM "sales"\."order""history"/);
  assert.match(inspectQueryFor({driver:"mysql"}, 'ab`cd').query, /FROM `ab``cd`/);
  assert.equal(sqlTablePick({driver:"mysql"}, {query:"SELECT 42"}, "orders").query, "SELECT 42");
});

test("catalog search matches business terms, preserves literal names and hides missing targets", async () => {
  const { filterTargets } = await import("../src/components/settings/datasources/catalog.ts");
  const glossary = { "pay-api": ["支付"], hidden: ["支付"], order_deposit: ["充值", "充币"] };
  const names = ["pay-api", "order_deposit", "支付回调"];
  assert.deepEqual(filterTargets(names, "支付", glossary), ["支付回调", "pay-api"]);
  assert.deepEqual(filterTargets(names, "充币", glossary), ["order_deposit"]);
  assert.deepEqual(filterTargets(names, "PAY", glossary), ["pay-api"]);
});

test("catalog step identifies each Logstore or index without showing connection IDs", async () => {
  const { catalogStep } = await import("../src/lib/catalogStep.ts");
  const args = { datasource: "opaque", targets: ["pay-api"] };
  assert.deepEqual(catalogStep("ds_describe", args, '[{"kind":"logstore"}]'), { key: "ds.tool.logFields", preview: "pay-api" });
  assert.equal(catalogStep("ds_describe", args, '[{"kind":"index"}]').key, "ds.tool.indexFields");
  assert.equal(catalogStep("ds_list_targets", { kind:"databases", query:"pay" }).preview, "pay");
  assert.equal(catalogStep("ds_search_schema", { project:"logs", query:"pay" }).key, "ds.tool.logs");
  assert.equal(catalogStep("ds_describe", args, "unavailable").key, "ds.tool.describe");
});

test("switching a PostgreSQL schema never keeps a stale generated preview", async () => {
  const { inspectQueryFor } = await import("../src/components/settings/datasources/util.ts");
  const { getDraft, patchDraft, switchQueryTarget } = await import("../src/components/settings/datasources/usePlayground.ts");
  const ds = { id: "pg-scope", driver: "postgres", database: "db" };
  const table = "sales.orders";
  patchDraft(ds.id, { table, query: inspectQueryFor(ds, table).query, schemaFilter: "sales" });
  switchQueryTarget(ds, { database: "db", schemaFilter: "support" });
  assert(!getDraft(ds.id).query.includes("sales"));
});

test("the daemon's remarks on SLS fields are shown in the reader's language", async () => {
  const { columnComment } = await import("../src/components/settings/datasources/util.ts");
  const shown = (c: string) => columnComment(c);
  assert.equal(shown("订单号"), "订单号");
  assert.equal(shown("a · b"), "a · b");
  assert.notEqual(shown("SQL analytics enabled (doc_value)"), "SQL analytics enabled (doc_value)");
  assert.equal(shown("订单号 · SQL analytics enabled"), "订单号 · " + shown("SQL analytics enabled"));
});
