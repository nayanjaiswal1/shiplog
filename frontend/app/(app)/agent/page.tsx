import type { Metadata } from "next";
import Link from "next/link";
import { Bot, ListChecks } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import type { AgentStatus, Page, UiTestSummary } from "@/lib/types";
import { AgentConsole } from "./agent-console";
import { RUN_STATUS } from "./ui-test";

export const metadata: Metadata = { title: "Browser agent" };

export default async function AgentPage({ searchParams }: { searchParams: Promise<{ cursor?: string }> }) {
  const { cursor } = await searchParams;
  const [status, tests] = await Promise.all([
    apiGet<AgentStatus>("/api/agent"),
    apiGet<Page<UiTestSummary>>(`/api/agent/tests${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`),
  ]);

  return (
    <>
      <PageHeader
        title="Browser agent"
        description="Describe a flow in plain words. The agent walks through it in a real browser, then saves the steps as a test you can rerun or export to Playwright."
      />
      <div className="flex flex-col gap-8">
        {status.enabled ? (
          <AgentConsole initialSession={status.sessions?.[0] ?? null} />
        ) : (
          <div className="card-base">
            <EmptyState icon={<Bot />} title="The browser agent is off on this server">
              Set <code>SHIPLOG_AGENT_API_KEY</code> for Anthropic, or <code>SHIPLOG_AGENT_PROVIDER=openai</code> with{" "}
              <code>SHIPLOG_AGENT_BASE_URL</code> and <code>SHIPLOG_AGENT_MODEL</code> for any OpenAI-compatible model, then restart. Saved tests
              below still run.
            </EmptyState>
          </div>
        )}

        <section aria-labelledby="saved-tests" className="card-base overflow-hidden">
          <div className="card-header">
            <h2 id="saved-tests">Saved tests</h2>
          </div>
          {tests.items.length === 0 && !cursor ? (
            <EmptyState icon={<ListChecks />} title="No saved tests yet">
              When the agent finishes a task, press Save as test. Its clicks, typing and checks become a test that runs without the AI.
            </EmptyState>
          ) : (
            <div className="table-cards">
              <table className="data-table">
                <thead>
                  <tr>
                    <th scope="col">Name</th>
                    <th scope="col">Steps</th>
                    <th scope="col">Last run</th>
                    <th scope="col">Created</th>
                  </tr>
                </thead>
                <tbody>
                  {tests.items.map((t) => (
                    <tr key={t.id}>
                      <td className="font-medium sm:max-w-0">
                        <Link href={`/agent/tests/${t.id}`} className="block truncate">
                          {t.name}
                        </Link>
                        <span className="block truncate text-xs font-normal text-muted-foreground">{t.start_url}</span>
                      </td>
                      <td data-label="Steps" className="tabular-nums">
                        {t.steps}
                      </td>
                      <td data-label="Last run">
                        {t.last_status ? (
                          <span className={`chip ${RUN_STATUS[t.last_status].className}`}>{RUN_STATUS[t.last_status].label}</span>
                        ) : (
                          <span className="text-muted-foreground">Never</span>
                        )}
                      </td>
                      <td data-label="Created" className="text-muted-foreground">
                        <RelativeTime iso={t.created_at} />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        <Pagination basePath="/agent" cursor={cursor} next={tests.next_cursor} />
      </div>
    </>
  );
}
