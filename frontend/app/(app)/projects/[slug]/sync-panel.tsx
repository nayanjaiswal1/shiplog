"use client";

import { RefreshCw } from "lucide-react";
import { useRouter } from "next/navigation";
import { type ReactNode, useEffect, useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Card } from "@nayanjaiswal1/kit/ui/card";
import type { SyncRun } from "@/lib/types";
import { startSync } from "../../actions";

const STATUS: Record<SyncRun["status"], { label: string; className: string }> = {
  running: { label: "Syncing", className: "chip-primary" },
  succeeded: { label: "Up to date", className: "chip-success" },
  failed: { label: "Failed", className: "chip-danger" },
};

const STATS = [
  ["prs", "PRs"],
  ["tags", "Tags"],
  ["issues", "Issues"],
  ["runs", "CI runs"],
] as const;

const POLL_MS = 3000;
const timeFmt = new Intl.DateTimeFormat("en", { dateStyle: "medium", timeStyle: "short" });

export function SyncPanel({
  slug,
  run,
  hasRepos,
  children,
}: {
  slug: string;
  run: SyncRun | null;
  hasRepos: boolean;
  /** Live-updates status, rendered on the server. */
  children?: ReactNode;
}) {
  const router = useRouter();
  const [pending, start] = useTransition();
  const running = run?.status === "running";

  // While a sync runs, re-render the server page every few seconds to pick up its status.
  useEffect(() => {
    if (!running) return;
    const id = setInterval(() => router.refresh(), POLL_MS);
    return () => clearInterval(id);
  }, [running, router]);

  const stats = run?.stats ?? {};
  const finished = run?.finished_at ?? run?.started_at;
  return (
    <Card as="section" aria-labelledby="sync">
      <div className="card-header">
        <h2 id="sync">GitHub sync</h2>
        <span className={`chip ${run ? STATUS[run.status].className : "chip-muted"}`}>
          <span aria-hidden className="size-1.5 rounded-pill bg-current" />
          {run ? STATUS[run.status].label : "Never synced"}
        </span>
      </div>
      <div aria-live="polite" className="flex flex-col gap-3 p-4 text-sm">
        {!run ? <p className="text-muted-foreground">Fetches merged PRs, version tags, issues and CI runs. Later syncs fetch only what changed.</p> : null}
        {running ? <p>Fetching from GitHub. This panel updates on its own.</p> : null}
        {run?.status === "failed" ? <p className="alert-error">{run.error}</p> : null}
        {run && !running ? (
          <>
            <p className="text-muted-foreground">
              Last run {finished ? <time dateTime={finished}>{timeFmt.format(new Date(finished))}</time> : null}. New since the run before:
            </p>
            <dl className="grid grid-cols-4 gap-2">
              {STATS.map(([k, label]) => (
                <div key={k} className="flex flex-col-reverse rounded-md bg-muted px-2 py-1.5">
                  <dt className="text-xs text-muted-foreground">{label}</dt>
                  <dd className="font-semibold tabular-nums">{stats[k] ?? 0}</dd>
                </div>
              ))}
            </dl>
          </>
        ) : null}
        <Button
          variant={run ? "outline" : "default"}
          disabled={pending || running || !hasRepos}
          onClick={() =>
            start(async () => {
              const res = await startSync(slug);
              if (res.ok) toast.success("Sync started");
              else toast.error(res.error ?? "Could not start the sync.");
            })
          }
        >
          <RefreshCw aria-hidden className={running ? "animate-spin" : undefined} />
          {running ? "Syncing…" : "Sync now"}
        </Button>
        {!hasRepos ? <p className="text-xs text-muted-foreground">Add a repo first.</p> : null}
        {children}
      </div>
    </Card>
  );
}
