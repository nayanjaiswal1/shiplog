import type { Metadata } from "next";
import Link from "next/link";
import { Rocket, Server } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import type { AgentKey, Page, ProjectSummary, Runner, TaskSummary } from "@/lib/types";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { StartPreview } from "./start-preview";
import { RepoRef, TaskStateChip } from "./state";

export const metadata: Metadata = { title: "Tasks" };

export default async function TasksPage({ searchParams }: { searchParams: Promise<{ cursor?: string }> }) {
  const { cursor } = await searchParams;
  // Runners and projects: only the first page, to know whether one exists and to fill the Start preview form.
  // Keys fill the Start preview key picker; failing to load them only hides it.
  const [page, runners, projects, ws, keys] = await Promise.all([
    apiGet<Page<TaskSummary>>(`/api/tasks${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`),
    apiGet<Page<Runner>>("/api/runners"),
    apiGet<Page<ProjectSummary>>("/api/projects"),
    activeWorkspace(),
    apiTry<Page<AgentKey>>("/api/agent-keys"),
  ]);
  const empty = page.items.length === 0 && !cursor;
  const noRunner = runners.items.length === 0;
  const start = <StartPreview projects={projects.items} moreProjects={Boolean(projects.next_cursor)} keys={keys.data?.items ?? []} />;

  return (
    <>
      <PageHeader title="Tasks" description="Live previews of a project's repo at one commit, run by your workspace's runner.">
        {empty ? null : (
          <div className="flex flex-wrap gap-2">
            <Button asChild variant="outline">
              <Link href="/settings/runners" className="hover:no-underline">
                <Server aria-hidden />
                Runners
              </Link>
            </Button>
            {start}
          </div>
        )}
      </PageHeader>

      {noRunner && !empty ? (
        <p className="alert-warning mb-4">
          <span>
            No runner is set up, so new previews cannot start.{" "}
            <Link href="/settings/runners">{canManage(ws) ? "Add a runner" : "See runners"}</Link>
          </span>
        </p>
      ) : null}

      {empty ? (
        <div className="card-base">
          <EmptyState
            icon={<Rocket />}
            title="Start your first preview"
            action={
              <>
                {start}
                {noRunner ? (
                  <Button asChild variant="outline">
                    <Link href="/settings/runners" className="hover:no-underline">
                      <Server aria-hidden />
                      Set up a runner
                    </Link>
                  </Button>
                ) : null}
              </>
            }
          >
            Pick a project, a repo and a branch. shiplog runs it in its own namespace and gives you a private link.
            {noRunner
              ? canManage(ws)
                ? " Previews run on a runner in your cluster: add one first."
                : ` Previews need a runner: ask an owner or admin of ${ws.name} to add one.`
              : null}
          </EmptyState>
        </div>
      ) : (
        <div className="card-base table-cards overflow-hidden">
          <table className="data-table">
            <thead>
              <tr>
                <th scope="col">Task</th>
                <th scope="col">State</th>
                <th scope="col">Repo</th>
                <th scope="col" className="w-36">
                  Created
                </th>
              </tr>
            </thead>
            <tbody>
              {page.items.map((t) => (
                <tr key={t.id} className="row-link relative">
                  <td>
                    <Link href={`/tasks/${t.id}`} className="flex min-w-0 flex-col text-foreground after:absolute after:inset-0 hover:no-underline">
                      <span className="flex min-w-0 items-baseline gap-2">
                        <span className="font-mono text-xs text-muted-foreground tabular-nums">#{t.number}</span>
                        <span className="truncate font-semibold">{t.title}</span>
                      </span>
                      <span className="truncate text-xs text-muted-foreground">{t.project?.name ?? "Deleted project"}</span>
                    </Link>
                  </td>
                  <td data-label="State">
                    <TaskStateChip state={t.state} />
                  </td>
                  <td data-label="Repo" className="min-w-0">
                    <RepoRef repo={t.repo} gitRef={t.ref} />
                  </td>
                  <td data-label="Created" className="text-muted-foreground">
                    <RelativeTime iso={t.created_at} />
                    {t.created_by ? <span className="block text-xs">by @{t.created_by.login}</span> : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {page.items.length === 0 ? <p className="px-4 py-6 text-sm text-muted-foreground">No more tasks.</p> : null}
        </div>
      )}
      <Pagination basePath="/tasks" cursor={cursor} next={page.next_cursor} />
    </>
  );
}
