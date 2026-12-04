import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, History } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { RelativeTime } from "@/components/relative-time";
import type { QaRun } from "@/lib/types";
import { AutoRefresh } from "../auto-refresh";
import { RUN_STATUS, tokens } from "../status";

type Params = { params: Promise<{ slug: string }>; searchParams: Promise<{ before?: string }> };

export const metadata: Metadata = { title: "Test runs" };

export default async function RunsPage({ params, searchParams }: Params) {
  const { slug } = await params;
  const { before } = await searchParams;
  const cursor = before && /^\d+$/.test(before) ? `?before=${before}` : "";
  const { items, next_cursor } = await apiGet<{ items: QaRun[]; next_cursor: string | null }>(
    `/api/projects/${encodeURIComponent(slug)}/qa/runs${cursor}`,
  );

  return (
    <>
      <AutoRefresh active={items.some((r) => r.status === "running")} />
      <Link href={`/projects/${slug}/tests`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Tests
      </Link>
      <PageHeader title="Run history" description="Every generate and run job, newest first." />
      <section aria-label="Runs" className="card-base overflow-hidden">
        {items.length === 0 ? (
          <EmptyState icon={<History />} title="No runs yet">
            Generate or run tests from the Tests page.
          </EmptyState>
        ) : (
          <div className="table-cards">
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">Run</th>
                  <th scope="col">Status</th>
                  <th scope="col">Result</th>
                  <th scope="col">Tokens</th>
                  <th scope="col">Started</th>
                </tr>
              </thead>
              <tbody>
                {items.map((r) => (
                  <tr key={r.id}>
                    <td>
                      <Link href={`/projects/${slug}/tests/runs/${r.id}`} className="font-medium">
                        #{r.id} {r.kind === "generate" ? "Generate tests" : "Test run"}
                      </Link>
                    </td>
                    <td data-label="Status">
                      <span className={`chip ${RUN_STATUS[r.status].className}`}>{RUN_STATUS[r.status].label}</span>
                    </td>
                    <td data-label="Result" className="tabular-nums text-muted-foreground">
                      {r.kind === "generate"
                        ? `${r.done} new tests`
                        : `${r.passed} passed · ${r.failed} failed · ${r.blocked} blocked${r.status === "running" ? ` (${r.done}/${r.total})` : ""}`}
                    </td>
                    <td data-label="Tokens" className="tabular-nums text-muted-foreground">
                      {tokens(r.input_tokens)} in · {tokens(r.output_tokens)} out
                    </td>
                    <td data-label="Started" className="text-muted-foreground">
                      <RelativeTime iso={r.started_at} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      {next_cursor ? (
        <Link href={`/projects/${slug}/tests/runs?before=${next_cursor}`} className="mt-4 inline-flex min-h-11 items-center text-sm">
          Older runs
        </Link>
      ) : null}
    </>
  );
}
