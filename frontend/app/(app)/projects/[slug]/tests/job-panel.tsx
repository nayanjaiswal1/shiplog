"use client";

import { Play, RotateCcw, Sparkles, Square } from "lucide-react";
import Link from "next/link";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import type { QaRun } from "@/lib/types";
import { cancelTestRun, generateTests, runTests } from "../../../actions";
import { AutoRefresh } from "./auto-refresh";

/** Generate / run buttons and the progress of the running job. */
export function JobPanel({
  slug,
  run,
  ready,
  caseCount,
  failingCount,
}: {
  slug: string;
  run: QaRun | null;
  ready: boolean;
  caseCount: number;
  failingCount: number;
}) {
  const [pending, start] = useTransition();
  const busy = pending || run !== null || !ready;

  function act(fn: () => Promise<{ ok?: boolean; error?: string }>, done: string) {
    start(async () => {
      const res = await fn();
      if (res.ok) toast.success(done);
      else toast.error(res.error ?? "Something went wrong.");
    });
  }

  const pct = run && run.total > 0 ? Math.round((run.done / run.total) * 100) : 0;
  return (
    <div className="flex flex-col gap-3">
      <AutoRefresh active={run !== null} />
      <div className="flex flex-wrap gap-2">
        <Button disabled={busy} onClick={() => act(() => generateTests(slug), "Claude is exploring your site")}>
          <Sparkles aria-hidden />
          {caseCount ? "Generate more tests" : "Generate tests"}
        </Button>
        <Button variant="outline" disabled={busy || caseCount === 0} onClick={() => act(() => runTests(slug, {}), "Test run started")}>
          <Play aria-hidden />
          Run all
        </Button>
        <Button
          variant="outline"
          disabled={busy || failingCount === 0}
          onClick={() => act(() => runTests(slug, { only_failed: true }), "Rerunning failing tests")}
        >
          <RotateCcw aria-hidden />
          Rerun failing ({failingCount})
        </Button>
      </div>
      {run ? (
        <div aria-live="polite" className="flex flex-col gap-2 rounded-md border border-primary/25 bg-primary/5 p-3 text-sm">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-medium">
              {run.kind === "generate"
                ? "Claude is exploring the site and writing tests…"
                : `Running tests: ${run.done} of ${run.total} (${run.passed} passed, ${run.failed} failed, ${run.blocked} blocked)`}
            </span>
            <span className="flex gap-2">
              <Button variant="ghost" size="sm" asChild>
                <Link href={`/projects/${slug}/tests/runs/${run.id}`} className="hover:no-underline">
                  Details
                </Link>
              </Button>
              <Button variant="ghost" size="sm" disabled={pending} onClick={() => act(() => cancelTestRun(slug, run.id), "Stopping")}>
                <Square aria-hidden />
                Stop
              </Button>
            </span>
          </div>
          {run.kind === "run" ? (
            <div role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label="Run progress" className="h-1.5 overflow-hidden rounded-pill bg-muted">
              <div className="h-full bg-primary transition-[width]" style={{ width: `${pct}%` }} />
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
