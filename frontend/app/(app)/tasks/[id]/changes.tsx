import { FileDiff } from "lucide-react";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import type { TaskChanges } from "@/lib/types";

const count = new Intl.NumberFormat("en");

/** The Changes tab: files the agent changed since the base commit (contract m5 §8). */
export function ChangesList({ result }: { result: { ok: true; data: TaskChanges } | { ok: false; error: string } }) {
  if (!result.ok) {
    return (
      <p role="alert" className="alert-error m-4 break-words">
        {result.error}
      </p>
    );
  }
  const { changes, truncated, unpushed } = result.data;
  if (changes.length === 0) {
    return (
      <EmptyState icon={<FileDiff />} title="No changes yet">
        Files the agent changes show here after each of its turns.
      </EmptyState>
    );
  }
  return (
    <>
      {unpushed ? (
        <p className="flex flex-wrap items-center gap-2 border-b border-border px-4 py-2 text-sm text-muted-foreground">
          <span className="chip chip-warning">
            <span aria-hidden className="size-1.5 rounded-pill bg-current" />
            Not pushed
          </span>
          Some of this work is not on GitHub yet.
        </p>
      ) : null}
      <ul className="divide-y divide-border">
        {changes.map((c) => (
          <li key={c.path} className="flex items-baseline gap-3 px-4 py-2 text-sm">
            <code className="min-w-0 flex-1 break-all text-xs">{c.path}</code>
            {c.binary ? (
              <span className="shrink-0 text-xs text-muted-foreground">binary</span>
            ) : (
              <span className="shrink-0 font-mono text-xs tabular-nums">
                <span className="text-success">+{count.format(c.added)}</span> <span className="text-destructive">−{count.format(c.removed)}</span>
              </span>
            )}
          </li>
        ))}
      </ul>
      {truncated ? <p className="border-t border-border px-4 py-2 text-sm text-muted-foreground">More files changed than listed here.</p> : null}
    </>
  );
}
