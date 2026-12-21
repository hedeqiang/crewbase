import type { GitCheck } from "../api/git";

const failures = new Set(["failure", "timed_out", "cancelled", "action_required", "startup_failure", "error"]);

export function checkState(check: GitCheck) {
  if (check.status !== "completed") return "pending";
  if (failures.has(check.conclusion)) return "failure";
  return check.conclusion === "success" ? "success" : "neutral";
}

// Keep every failure and active check visible, even on large CI matrices.
// Sorting copies also keeps GitHub's order within each group.
export function checkSummary(runs: GitCheck[]) {
  const groups: Record<ReturnType<typeof checkState>, GitCheck[]> = { failure: [], pending: [], success: [], neutral: [] };
  for (const run of runs) groups[checkState(run)].push(run);
  const failed = groups.failure.length;
  const pending = groups.pending.length;
  return {
    failed, pending, neutral: groups.neutral.length,
    ordered: [...groups.failure, ...groups.pending, ...groups.success, ...groups.neutral],
    limit: Math.max(5, failed + pending),
  };
}
