import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ChevronLeft, History } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { RefreshPoller } from "@nayanjaiswal1/kit/ui/refresh-poller";
import { RelativeTime } from "@/components/relative-time";
import type { UiTest, UiTestRun } from "@/lib/types";
import { RUN_STATUS, stepLabel } from "../../ui-test";
import { TestActions } from "./test-actions";

export const metadata: Metadata = { title: "Saved test" };

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const seconds = new Intl.NumberFormat("en", { maximumFractionDigits: 1 });

export default async function TestPage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  if (!UUID.test(id)) notFound();
  const [test, { items: runs }] = await Promise.all([
    apiGet<UiTest>(`/api/agent/tests/${id}`),
    apiGet<{ items: UiTestRun[] }>(`/api/agent/tests/${id}/runs`),
  ]);
  const active = runs.some((r) => r.status === "queued" || r.status === "running");
  const steps = test.spec.steps;

  return (
    <>
      <RefreshPoller active={active} intervalMs={2000} />
      <Link href="/agent" className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground">
        <ChevronLeft aria-hidden className="size-4" />
        Browser agent
      </Link>
      <PageHeader title={test.spec.name} description={test.spec.task || undefined}>
        <TestActions id={id} name={test.spec.name} />
      </PageHeader>

      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <section aria-labelledby="steps" className="card-base">
          <div className="card-header">
            <h2 id="steps">Steps</h2>
            <span className="text-sm tabular-nums text-muted-foreground">{steps.length}</span>
          </div>
          <ol className="divide-y divide-border text-sm">
            {steps.map((s, i) => (
              <li key={i} className="flex gap-3 px-4 py-2.5">
                <span className="w-6 shrink-0 text-right tabular-nums text-muted-foreground">{i + 1}</span>
                <span className={`min-w-0 break-words ${s.action.startsWith("expect_") ? "font-medium" : ""}`}>{stepLabel(s)}</span>
              </li>
            ))}
          </ol>
        </section>

        <section aria-labelledby="runs" className="card-base overflow-hidden">
          <div className="card-header">
            <h2 id="runs">Runs</h2>
            <span className="text-sm text-muted-foreground">Latest 20</span>
          </div>
          {runs.length === 0 ? (
            <EmptyState icon={<History />} title="Not run yet">
              Press Run test. It replays the steps in a fresh browser without the AI.
            </EmptyState>
          ) : (
            <ul className="divide-y divide-border text-sm" aria-live="polite">
              {runs.map((r) => {
                const failed = r.result.steps?.find((s) => !s.ok);
                return (
                  <li key={r.id} className="flex flex-col gap-1 px-4 py-3">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className={`chip ${RUN_STATUS[r.status].className}`}>{RUN_STATUS[r.status].label}</span>
                      <span className="text-muted-foreground">
                        <RelativeTime iso={r.created_at} />
                      </span>
                      {r.finished_at && r.result.ms > 0 ? (
                        <span className="ml-auto tabular-nums text-muted-foreground">{seconds.format(r.result.ms / 1000)}&nbsp;s</span>
                      ) : null}
                    </div>
                    {failed ? (
                      <p className="break-words text-destructive">
                        Step {failed.index + 1}
                        {steps[failed.index] ? ` (${stepLabel(steps[failed.index])})` : ""}: {failed.error}
                      </p>
                    ) : null}
                    {r.error ? <p className="break-words text-destructive">{r.error}</p> : null}
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      </div>
    </>
  );
}
