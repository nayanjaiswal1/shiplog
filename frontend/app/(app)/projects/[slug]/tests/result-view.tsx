import { RelativeTime } from "@/components/relative-time";
import type { QaResult } from "@/lib/types";
import { duration, StatusChip } from "./status";

/** One test outcome: verdict, the agent's steps, and the final screenshot. */
export function ResultView({ slug, result }: { slug: string; result: QaResult }) {
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <StatusChip status={result.status} />
        <span className="text-muted-foreground">
          <RelativeTime iso={result.created_at} /> · {duration(result.duration_ms)} · {result.steps.length} steps
        </span>
      </div>
      {result.summary ? <p className="text-sm">{result.summary}</p> : null}
      <div className="grid gap-4 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <ol className="flex flex-col gap-1.5 text-sm">
          {result.steps.length === 0 ? <li className="text-muted-foreground">No browser steps.</li> : null}
          {result.steps.map((s, i) => (
            <li key={i} className="flex gap-2">
              <span className="w-6 shrink-0 text-right font-mono text-xs leading-5 text-muted-foreground">{i + 1}</span>
              <span className="flex min-w-0 flex-col">
                <span className="break-words">{s.detail || s.action}</span>
                {s.detail ? <span className="break-all font-mono text-xs text-muted-foreground">{s.action}</span> : null}
                {s.error ? <span className="text-xs text-destructive">{s.error}</span> : null}
              </span>
            </li>
          ))}
        </ol>
        {result.has_screenshot ? (
          <a href={`/api/projects/${slug}/qa/results/${result.id}/screenshot`} target="_blank" rel="noreferrer" className="h-fit">
            {/* eslint-disable-next-line @next/next/no-img-element -- per-user API image */}
            <img
              src={`/api/projects/${slug}/qa/results/${result.id}/screenshot`}
              alt={`The page when ${result.case_code} ended`}
              loading="lazy"
              className="w-full rounded-md border border-border"
            />
          </a>
        ) : (
          <p className="text-sm text-muted-foreground">No screenshot kept for this run.</p>
        )}
      </div>
    </div>
  );
}
