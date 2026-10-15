import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/components/agents/BackupTab.vue", import.meta.url), "utf8");
const fn = (name) => source.match(new RegExp(`(?:async )?function ${name}\\([^]*?\\n\\}`))[0];
const context = vm.createContext({});
for (const name of ["localTimezone", "parseSchedule", "buildSchedule", "formatSchedule", "scheduleProblem"]) {
  vm.runInContext(fn(name), context);
}
const call = (expression, value) => {
  context.value = value;
  return vm.runInContext(expression, context);
};

test("legacy schedules stay in UTC so editing never shifts the run hour", () => {
  for (const [stored, expected] of [
    ["hourly", { schedule_kind: "hourly", schedule_timezone: "UTC" }],
    ["daily 22:00", { schedule_kind: "daily", schedule_time: "22:00", schedule_timezone: "UTC" }],
    ["22:00", { schedule_kind: "daily", schedule_time: "22:00", schedule_timezone: "UTC" }],
  ]) {
    const parsed = call("parseSchedule(value)", stored);
    for (const [key, want] of Object.entries(expected)) assert.equal(parsed[key], want, `${stored}: ${key}`);
  }
});

test("empty and unparsable schedules fall back to off in the local zone", () => {
  for (const stored of ["", "   ", "{nope", "irgendwas"]) {
    const parsed = call("parseSchedule(value)", stored);
    assert.equal(parsed.schedule_kind, "");
    assert.equal(call("buildSchedule(value)", parsed), "");
  }
  assert.equal(call("parseSchedule(value)", "").schedule_timezone, call("localTimezone()", null));
});

test("weekly and monthly calendars survive a parse and build round trip", () => {
  for (const stored of [
    '{"kind":"weekly","time":"22:00","timezone":"Europe/Berlin","weekdays":[5,1,1]}',
    '{"kind":"monthly","time":"03:30","timezone":"UTC","month_day":0}',
    '{"kind":"monthly","time":"03:30","timezone":"UTC","month_day":28}',
    '{"kind":"daily","time":"01:15","timezone":"Europe/Vienna"}',
    '{"kind":"hourly","time":"00:00","timezone":"UTC"}',
  ]) {
    const built = JSON.parse(call("buildSchedule(value)", call("parseSchedule(value)", stored)));
    const want = JSON.parse(stored);
    assert.equal(built.kind, want.kind);
    assert.equal(built.timezone, want.timezone);
    if (want.kind !== "hourly") assert.equal(built.time, want.time);
    // Duplicate weekdays collapse and are sorted; 0 keeps meaning "last day".
    if (want.weekdays) assert.deepEqual(built.weekdays, [...new Set(want.weekdays)].sort((a, b) => a - b));
    if (want.month_day !== undefined) assert.equal(built.month_day, want.month_day);
  }
});

test("invalid calendar values are repaired instead of being sent on", () => {
  const parsed = call("parseSchedule(value)", '{"kind":"nightly","time":"2500","timezone":"","weekdays":[0,9,3],"month_day":99}');
  assert.equal(parsed.schedule_kind, "");
  assert.equal(parsed.schedule_time, "02:00");
  assert.equal(parsed.schedule_timezone, "UTC");
  assert.deepEqual(Array.from(parsed.schedule_weekdays), [3]);
  assert.equal(parsed.schedule_month_day, 31);
  assert.equal(parsed.schedule_month_last, false);
});

test("schedule labels name interval, time and zone", () => {
  for (const [stored, expected] of [
    ["", "Aus"],
    ["hourly", "Stündlich"],
    ["daily 22:00", "Täglich 22:00 · UTC"],
    ['{"kind":"weekly","time":"22:00","timezone":"Europe/Berlin","weekdays":[1,5]}', "Mo, Fr 22:00 · Europe/Berlin"],
    ['{"kind":"monthly","time":"03:30","timezone":"UTC","month_day":0}', "Monatlich am letzten Tag 03:30 · UTC"],
    ['{"kind":"monthly","time":"03:30","timezone":"UTC","month_day":7}', "Monatlich am 7. 03:30 · UTC"],
    ['{"kind":"hourly","time":"00:00","timezone":"UTC"}', "Stündlich"],
  ]) {
    assert.equal(call("formatSchedule(value)", stored), expected, stored);
  }
});

test("a weekly schedule without a weekday is refused before saving", () => {
  assert.match(call("scheduleProblem(value)", { schedule_kind: "weekly", schedule_weekdays: [] }), /Wochentag/);
  assert.equal(call("scheduleProblem(value)", { schedule_kind: "weekly", schedule_weekdays: [2] }), "");
  assert.equal(call("scheduleProblem(value)", { schedule_kind: "daily" }), "");
});
