import type { TaskState } from "@/lib/types";
import { asleepLabel, waking } from "./sleep";

const STATE: Record<TaskState, { label: string; className: string }> = {
  queued: { label: "Queued", className: "chip-muted" },
  preparing: { label: "Preparing", className: "chip-primary" },
  needs_approval: { label: "Needs approval", className: "chip-warning" },
  starting: { label: "Starting", className: "chip-primary" },
  ready: { label: "Ready", className: "chip-success" },
  asleep: { label: "Asleep", className: "chip-muted" },
  failed: { label: "Failed", className: "chip-danger" },
  deleting: { label: "Deleting", className: "chip-muted" },
  closed: { label: "Closed", className: "chip-muted" },
};

/**
 * Task state as a dot plus a word, never colour alone. detail: an asleep task waking up says so.
 * runnersFull: a queued task says it waits for a slot.
 */
export function TaskStateChip({ state, detail = "", runnersFull = false }: { state: TaskState; detail?: string; runnersFull?: boolean }) {
  const s = state === "queued" && runnersFull ? { label: "Waiting for a slot", className: "chip-warning" } : STATE[state];
  const up = waking(state, detail);
  return (
    <span className={`chip ${up ? "chip-primary" : s.className}`}>
      <span aria-hidden className={`size-1.5 rounded-pill bg-current ${up ? "motion-safe:animate-pulse" : state === "asleep" ? "opacity-60" : ""}`} />
      {asleepLabel(state, detail) ?? s.label}
    </span>
  );
}

/** "acme/web@main" with the repo and ref in mono. */
export function RepoRef({ repo, gitRef }: { repo: string; gitRef: string }) {
  return (
    <span className="min-w-0 break-all font-mono text-sm">
      {repo}
      <span className="text-muted-foreground">@</span>
      {gitRef}
    </span>
  );
}
