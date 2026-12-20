import assert from "node:assert/strict";
import test from "node:test";
import { invalidClock, nextDateExample } from "../src/lib/scheduleInput.ts";

test("routine time feedback handles common invalid hours and minutes without rejecting other schedules", () => {
  for (const v of ["daily 25:78", "daily 24:00", "weekly fri 15:60", "weekly 09:00", "daily 9pm", "weekly xyz 09:00"]) assert.equal(invalidClock(v), true, v);
  for (const v of ["daily 0:00", "WEEKLY Monday 23:59", "weekly sat 8:5", "every 30m", "webhook", "0 9 * * *", "manual"]) assert.equal(invalidClock(v), false, v);
  assert.equal(nextDateExample(new Date(2026, 11, 31, 23)), "2027-01-01");
});
