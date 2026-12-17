// Fixed POSIX command, sent only on an explicit click through the bound SSH
// workspace. Paths and labels from the UI never become shell arguments.
const git = "git --no-pager --no-optional-locks -c core.fsmonitor=false -c color.ui=false";
const diff = git + " diff --relative --no-ext-diff --no-textconv --no-color --ignore-submodules=all";
export const sshChangesCommand = [
  git + " status --short --branch --ignore-submodules=all -- .",
  "printf '\\000'",
  diff + " --cached -- .",
  "printf '\\000'",
  diff + " -- .",
].join(" && ");

export function splitChanges(output: string) {
  // The SSH service limits combined output. Keep any partial last section
  // and its truncation notice even when a separator didn't arrive.
  const [status, staged = "", work = ""] = output.split("\0");
  return { status, staged, work };
}
