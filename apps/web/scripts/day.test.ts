import test from "node:test";
import assert from "node:assert/strict";
import { dayGroups, localDay, type DayEntry } from "../src/lib/day.ts";

test("use viewer midnights across DST and calendar rollovers", () => {
  const before = process.env.TZ;
  try {
    process.env.TZ = "America/New_York";
    assert.deepEqual(localDay(new Date("2026-03-08T11:00:00Z")), {
      from: "2026-03-08T05:00:00.000Z", until: "2026-03-09T04:00:00.000Z",
    });
    assert.deepEqual(localDay(new Date("2026-11-01T22:00:00Z")), {
      from: "2026-11-01T04:00:00.000Z", until: "2026-11-02T05:00:00.000Z",
    });
    process.env.TZ = "Asia/Shanghai";
    assert.deepEqual(localDay(new Date("2026-12-31T16:00:00Z")), {
      from: "2026-12-31T16:00:00.000Z", until: "2027-01-01T16:00:00.000Z",
    });
  } finally {
    if (before === undefined) delete process.env.TZ;
    else process.env.TZ = before;
  }
});

test("only quiet checks fold; failures, alerts and results stay visible", () => {
  const row: DayEntry = { agent: "a", at: "2026-12-31T16:00:00Z", kind: "routine", status: "quiet" };
  const visible: DayEntry[] = [{ ...row, status: "failed" }, { ...row, status: "attention" }, { ...row, kind: "reply" }];
  assert.deepEqual(dayGroups([visible[0], row, ...visible.slice(1)]), { visible, quiet: [row] });
});
