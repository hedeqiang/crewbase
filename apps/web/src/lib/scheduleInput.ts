// Match the daily/weekly clock syntax in features/schedule/cron.go. The
// scheduler remains authoritative for intervals, cron and one-off dates.
export function invalidClock(raw: string) {
  const parts = raw.trim().toLowerCase().split(/\s+/);
  if (parts[0] !== "daily" && parts[0] !== "weekly") return false;
  const weekly = parts[0] === "weekly";
  if (parts.length !== (weekly ? 3 : 2)) return true;
  if (weekly && !/^(sun|mon|tue|wed|thu|fri|sat)/.test(parts[1])) return true;
  const time = /^(\d+):(\d+)$/.exec(parts[parts.length - 1]);
  return !time || Number(time[1]) > 23 || Number(time[2]) > 59;
}

export function nextDateExample(now = new Date()): string {
  const date = new Date(now);
  date.setDate(date.getDate() + 1);
  return [date.getFullYear(), String(date.getMonth() + 1).padStart(2, "0"), String(date.getDate()).padStart(2, "0")].join("-");
}
