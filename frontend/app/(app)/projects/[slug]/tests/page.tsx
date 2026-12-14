import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, FlaskConical, History } from "lucide-react";
import { apiGet } from "@/shared/api/server";
import { Button } from "@/shared/ui/button";
import { EmptyState } from "@/shared/ui/empty-state";
import { PageHeader } from "@/shared/ui/page-header";
import { SegmentedTabs } from "@/shared/ui/segmented-tabs";
import { RelativeTime } from "@/components/relative-time";
import type { ChatState, QaCase, QaOverview } from "@/lib/types";
import { BrowserAgent } from "./browser-agent";
import { JobPanel } from "./job-panel";
import { SettingsForm } from "./settings-form";
import { PRIORITY_CLASS, StatusChip } from "./status";

type Params = { params: Promise<{ slug: string }>; searchParams: Promise<{ status?: string }> };

export const metadata: Metadata = { title: "Tests" };

const failing = (c: QaCase) => c.status === "failed" || c.status === "blocked" || c.status === "error";

function CaseTable({ slug, cases }: { slug: string; cases: QaCase[] }) {
  if (cases.length === 0) {
    return <p className="p-6 text-center text-sm text-muted-foreground">No tests in this view.</p>;
  }
  const features = Map.groupBy(cases, (c) => c.feature);
  return (
    <div className="flex flex-col">
      {[...features].map(([feature, list]) => (
        <section key={feature} aria-label={feature} className="border-t border-border first:border-t-0">
          <h3 className="flex items-center justify-between bg-muted/50 px-4 py-2 text-sm">
            {feature}
            <span className="text-xs font-normal text-muted-foreground tabular-nums">
              {list.filter((c) => c.status === "passed").length}/{list.length} passing
            </span>
          </h3>
          <div className="table-cards">
            <table className="data-table">
              <thead className="sr-only">
                <tr>
                  <th scope="col">Test</th>
                  <th scope="col">Priority</th>
                  <th scope="col">Status</th>
                  <th scope="col">Last run</th>
                </tr>
              </thead>
              <tbody>
                {list.map((c) => (
                  <tr key={c.id}>
                    <td className="min-w-0">
                      <Link href={`/projects/${slug}/tests/${c.id}`} className="flex flex-col gap-0.5">
                        <span className="font-mono text-xs text-muted-foreground">{c.code}</span>
                        <span className="font-medium">{c.title}</span>
                      </Link>
                    </td>
                    <td data-label="Priority" className="w-24">
                      <span className={`chip ${PRIORITY_CLASS[c.priority]} capitalize`}>{c.priority}</span>
                    </td>
                    <td data-label="Status" className="w-28">
                      <StatusChip status={c.status} />
                    </td>
                    <td data-label="Last run" className="w-32 text-muted-foreground">
                      {c.last_run_at ? <RelativeTime iso={c.last_run_at} /> : "Never"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ))}
    </div>
  );
}

export default async function TestsPage({ params, searchParams }: Params) {
  const { slug } = await params;
  const { status } = await searchParams;
  const base = `/api/projects/${encodeURIComponent(slug)}/qa`;
  const [qa, chat] = await Promise.all([apiGet<QaOverview>(base), apiGet<ChatState>(`${base}/agent`)]);
  const { cases, settings } = qa;
  const passed = cases.filter((c) => c.status === "passed").length;
  const failingCases = cases.filter(failing);
  const notRun = cases.filter((c) => c.status === "");
  const ran = cases.length - notRun.length;
  const ready = qa.enabled && qa.has_key;

  return (
    <>
      <Link href={`/projects/${slug}`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Project
      </Link>
      <PageHeader title="Tests" description="Claude writes end-to-end tests from your site, repos and notes, then runs them in a real browser.">
        <Button variant="outline" asChild>
          <Link href={`/projects/${slug}/tests/runs`} className="hover:no-underline">
            <History aria-hidden />
            Run history
          </Link>
        </Button>
      </PageHeader>

      <div className="flex flex-col gap-6">
        {!qa.enabled ? <p className="alert-error">AI testing is not set up on this server: it needs a headless browser (SHIPLOG_BROWSER_URL).</p> : null}
        {qa.enabled && !qa.has_key ? (
          <p className="alert-warning">
            <span>
              Add your Anthropic API key in <Link href="/settings/ai">Settings → AI testing</Link> to generate and run tests. Usage bills your Anthropic account.
            </span>
          </p>
        ) : null}

        <section aria-labelledby="agent" className="flex flex-col gap-3">
          <div>
            <h2 id="agent">Browser agent</h2>
            <p className="text-sm text-muted-foreground">Describe a flow in plain words. The agent walks through it in a real browser, then saves the steps as a test you can rerun.</p>
          </div>
          <BrowserAgent slug={slug} initial={chat} ready={ready} />
        </section>

        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
          <section aria-labelledby="cases" className="card-base min-w-0 overflow-hidden">
            <div className="card-header flex-wrap gap-2">
              <h2 id="cases">Test cases</h2>
              <span className="text-sm text-muted-foreground tabular-nums">
                {cases.length ? `${passed} of ${ran} passing${ran ? ` (${Math.round((passed / ran) * 100)}%)` : ""} · ${cases.length} total` : "None yet"}
              </span>
            </div>
            <div className="border-b border-border p-4">
              <JobPanel slug={slug} run={qa.active_run} ready={ready && settings.target_url !== ""} caseCount={cases.length} failingCount={failingCases.length} />
              {settings.target_url === "" ? <p className="mt-2 text-sm text-muted-foreground">Set the site URL first.</p> : null}
            </div>
            {cases.length === 0 ? (
              <EmptyState icon={<FlaskConical />} title="No tests yet">
                Set the site URL, then Generate tests: Claude explores the site and writes cases grouped by feature. Or record one with the browser agent.
              </EmptyState>
            ) : (
              <div className="p-4">
                <SegmentedTabs
                  label="Filter tests"
                  param="status"
                  initial={status}
                  tabs={[
                    { id: "all", label: `All (${cases.length})`, content: <CaseTable slug={slug} cases={cases} /> },
                    { id: "failing", label: `Failing (${failingCases.length})`, content: <CaseTable slug={slug} cases={failingCases} /> },
                    { id: "passed", label: `Passed (${passed})`, content: <CaseTable slug={slug} cases={cases.filter((c) => c.status === "passed")} /> },
                    { id: "not-run", label: `Not run (${notRun.length})`, content: <CaseTable slug={slug} cases={notRun} /> },
                  ]}
                />
              </div>
            )}
          </section>
          <SettingsForm slug={slug} settings={settings} />
        </div>
      </div>
    </>
  );
}
