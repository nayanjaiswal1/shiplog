import type { TaskState } from "@/lib/types";

const STATE: Record<TaskState, { label: string; className: string }> = {
  queued: { label: "Queued", className: "chip-muted" },
  preparing: { label: "Preparing", className: "chip-primary" },
  needs_approval: { label: "Needs approval", className: "chip-warning" },
  starting: { label: "Starting", className: "chip-primary" },
  ready: { label: "Ready", className: "chip-success" },
  failed: { label: "Failed", className: "chip-danger" },
  deleting: { label: "Deleting", className: "chip-muted" },
  closed: { label: "Closed", className: "chip-muted" },
};

/** Task state as a dot plus a word, never colour alone. */
export function TaskStateChip({ state }: { state: TaskState }) {
  const s = STATE[state];
  return (
    <span className={`chip ${s.className}`}>
      <span aria-hidden className="size-1.5 rounded-pill bg-current" />
      {s.label}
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
