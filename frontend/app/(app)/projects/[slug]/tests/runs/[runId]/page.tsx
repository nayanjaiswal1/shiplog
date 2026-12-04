import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ArrowLeft, FlaskConical } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import type { QaResult, QaRun } from "@/lib/types";
import { AutoRefresh } from "../../auto-refresh";
import { JobPanel } from "../../job-panel";
import { ResultView } from "../../result-view";
import { RUN_STATUS, tokens } from "../../status";

type Params = { params: Promise<{ slug: string; runId: string }> };

export const metadata: Metadata = { title: "Test run" };

export default async function RunPage({ params }: Params) {
  const { slug, runId } = await params;
  if (!/^\d+$/.test(runId)) notFound();
  const { run, results } = await apiGet<{ run: QaRun; results: QaResult[] }>(`/api/projects/${encodeURIComponent(slug)}/qa/runs/${runId}`);
  const running = run.status === "running";

  return (
    <>
      <AutoRefresh active={running} />
      <Link href={`/projects/${slug}/tests/runs`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Run history
      </Link>
      <PageHeader
        title={`#${run.id} ${run.kind === "generate" ? "Generate tests" : "Test run"}`}
        description={`${tokens(run.input_tokens)} input · ${tokens(run.output_tokens)} output tokens`}
      >
        <span className={`chip ${RUN_STATUS[run.status].className}`}>{RUN_STATUS[run.status].label}</span>
      </PageHeader>
      <div className="flex flex-col gap-4">
        {run.error ? <p className="alert-error">{run.error}</p> : null}
        {running ? <JobPanel slug={slug} run={run} ready={false} caseCount={0} failingCount={0} /> : null}
        {run.kind === "generate" && !running ? (
          <p className="text-sm">
            {run.done} new tests written. <Link href={`/projects/${slug}/tests`}>See them on the Tests page</Link>.
          </p>
        ) : null}
        {run.kind === "run" && results.length === 0 ? (
          <EmptyState icon={<FlaskConical />} title={running ? "First test is running" : "No results"}>
            {running ? "Results show up here as each test finishes." : "This run stopped before any test finished."}
          </EmptyState>
        ) : null}
        {results.map((r) => (
          <section key={r.id} aria-labelledby={`r-${r.id}`} className="card-base">
            <div className="card-header">
              <h2 id={`r-${r.id}`} className="min-w-0 truncate">
                <Link href={`/projects/${slug}/tests/${r.case_id}`}>
                  <span className="font-mono text-sm text-muted-foreground">{r.case_code}</span> {r.case_title}
                </Link>
              </h2>
            </div>
            <div className="p-4">
              <ResultView slug={slug} result={r} />
            </div>
          </section>
        ))}
      </div>
    </>
  );
}
