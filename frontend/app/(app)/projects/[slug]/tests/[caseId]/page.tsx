import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, FlaskConical } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { RelativeTime } from "@/components/relative-time";
import type { QaCase, QaOverview, QaResult } from "@/lib/types";
import { ResultView } from "../result-view";
import { PRIORITY_CLASS, StatusChip } from "../status";
import { CaseActions } from "./case-actions";

type Params = { params: Promise<{ slug: string; caseId: string }> };

export const metadata: Metadata = { title: "Test case" };

export default async function CasePage({ params }: Params) {
  const { slug, caseId } = await params;
  const base = `/api/projects/${encodeURIComponent(slug)}/qa`;
  const [{ case: tc, history }, qa] = await Promise.all([
    apiGet<{ case: QaCase; history: QaResult[] }>(`${base}/cases/${encodeURIComponent(caseId)}`),
    apiGet<QaOverview>(base),
  ]);
  const [latest, ...older] = history;
  const canRun = qa.enabled && qa.has_key && qa.active_run === null && qa.settings.target_url !== "";

  return (
    <>
      <Link href={`/projects/${slug}/tests`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Tests
      </Link>
      <PageHeader title={tc.title} description={<p className="font-mono text-sm text-muted-foreground">{tc.code} · {tc.feature}</p>}>
        <CaseActions slug={slug} caseId={tc.id} code={tc.code} canRun={canRun} />
      </PageHeader>
      {qa.active_run ? <p className="alert-warning mb-4">A job is running. Run this test when it finishes.</p> : null}

      <div className="grid gap-6 lg:grid-cols-[20rem_minmax(0,1fr)]">
        <section aria-labelledby="plan" className="card-base h-fit">
          <div className="card-header">
            <h2 id="plan">Test plan</h2>
            <span className={`chip ${PRIORITY_CLASS[tc.priority]} capitalize`}>{tc.priority}</span>
          </div>
          <div className="flex flex-col gap-4 p-4 text-sm">
            <ol className="flex list-decimal flex-col gap-1.5 pl-5">
              {tc.steps.map((s, i) => (
                <li key={i}>{s}</li>
              ))}
            </ol>
            <div>
              <h3 className="text-xs font-medium text-muted-foreground">Expected</h3>
              <p>{tc.expected || "Every step completes without an error."}</p>
            </div>
            {tc.needs_login ? <p className="text-muted-foreground">Signs in with the project&apos;s test account.</p> : null}
          </div>
        </section>

        <div className="flex min-w-0 flex-col gap-6">
          <section aria-labelledby="latest" className="card-base">
            <div className="card-header">
              <h2 id="latest">Latest result</h2>
              <StatusChip status={tc.status} />
            </div>
            <div className="p-4">
              {latest ? (
                <ResultView slug={slug} result={latest} />
              ) : (
                <EmptyState icon={<FlaskConical />} title="Not run yet">
                  Run the test to see each step the agent takes and a screenshot of where it ended.
                </EmptyState>
              )}
            </div>
          </section>

          {older.length ? (
            <section aria-labelledby="history" className="card-base overflow-hidden">
              <div className="card-header">
                <h2 id="history">History</h2>
              </div>
              <ul className="divide-y divide-border text-sm">
                {older.map((r) => (
                  <li key={r.id} className="flex flex-col gap-1 px-4 py-3 sm:flex-row sm:items-center sm:gap-3">
                    <StatusChip status={r.status} />
                    <Link href={`/projects/${slug}/tests/runs/${r.run_id}`} className="shrink-0 text-muted-foreground">
                      Run #{r.run_id} · <RelativeTime iso={r.created_at} />
                    </Link>
                    <span className="min-w-0 truncate text-muted-foreground">{r.summary}</span>
                  </li>
                ))}
              </ul>
            </section>
          ) : null}
        </div>
      </div>
    </>
  );
}
