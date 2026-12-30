import type { Metadata } from "next";
import Link from "next/link";
import { FilterX, ListChecks, Moon, Rocket, Server, TriangleAlert } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import { SelectField } from "@/components/select-field";
import type { AgentKey, Page, ProjectSummary, RunnerPage, SetupChecks, TaskDetail, TaskLimitsView, TaskMessage, TaskState, TaskSummary } from "@/lib/types";
import { SLUG_PATTERN } from "@/lib/validation";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { UUID } from "./ids";
import { AGENT_NAME, formatMiB, taskTypeLabel } from "./labels";
import { duplicatePrefill, hasUsableRunner, runnersFull, type DuplicatePrefill } from "./settings-form";
import { StartPreview } from "./start-preview";
import { ASK_DELETE_TEXT, sleptTooLong } from "./sleep";
import { RepoRef, TaskStateChip } from "./state";

export const metadata: Metadata = { title: "Tasks" };

const STATES: { value: "" | "open" | TaskState; label: string }[] = [
  { value: "", label: "Any state" },
  { value: "open", label: "Open" },
  { value: "queued", label: "Queued" },
  { value: "preparing", label: "Preparing" },
  { value: "needs_approval", label: "Needs approval" },
  { value: "starting", label: "Starting" },
  { value: "ready", label: "Ready" },
  { value: "asleep", label: "Asleep" },
  { value: "failed", label: "Failed" },
  { value: "deleting", label: "Deleting" },
  { value: "closed", label: "Closed" },
];
const TYPES = [
  { value: "", label: "Any type" },
  { value: "full", label: "Full stack" },
  { value: "ui", label: "UI only" },
  { value: "backend", label: "Shared backend" },
];
const AGENTS = [
  { value: "", label: "Any agent" },
  { value: "claude", label: "Claude Code" },
  { value: "codex", label: "Codex" },
  { value: "none", label: "None" },
];

type Filters = { project: string; state: string; type: string; agent: string };

/** Pages of 50 messages, newest first; the first message is on the last page. */
const MAX_MESSAGE_PAGES = 20;

/**
 * The prompt of a task's first message. ponytail: walks at most MAX_MESSAGE_PAGES pages (1000 messages) newest
 * first; a longer chat duplicates without its prompt. Upgrade: an oldest-first order on the messages list.
 */
async function firstMessage(id: string): Promise<string> {
  let cursor = "";
  let oldest: TaskMessage | undefined;
  for (let i = 0; i < MAX_MESSAGE_PAGES; i++) {
    const res = await apiTry<Page<TaskMessage>>(`/api/tasks/${id}/messages${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`);
    if (!res.ok || !res.data) return "";
    oldest = res.data.items?.at(-1) ?? oldest;
    cursor = res.data.next_cursor ?? "";
    if (!cursor) return oldest?.body ?? "";
  }
  return "";
}

/** /tasks?new=1&from=<id>: what the Start dialog starts with; a task the caller cannot see opens an empty dialog. */
async function loadPrefill(from: string | undefined): Promise<DuplicatePrefill | undefined> {
  if (!from || !UUID.test(from)) return undefined;
  const task = await apiTry<TaskDetail>(`/api/tasks/${from}`);
  if (!task.ok || !task.data) return undefined;
  return duplicatePrefill(task.data, task.data.agent ? await firstMessage(from) : "") ?? undefined;
}
const pick = (v: string | undefined, options: { value: string }[]) => (v && options.some((o) => o.value === v) ? v : "");

/** The filters of the URL that the API accepts (§5.6); anything else is dropped, never sent as a 422. */
function readFilters(sp: Partial<Filters>): Filters {
  return {
    project: sp.project && SLUG_PATTERN.test(sp.project) ? sp.project : "",
    state: pick(sp.state, STATES),
    type: pick(sp.type, TYPES),
    agent: pick(sp.agent, AGENTS),
  };
}

export default async function TasksPage({ searchParams }: { searchParams: Promise<Partial<Filters> & { cursor?: string; new?: string; from?: string }> }) {
  const sp = await searchParams;
  const { cursor } = sp;
  const startNew = sp.new === "1";
  const filters = readFilters(sp);
  const query = new URLSearchParams(Object.entries(filters).filter(([, v]) => v));
  const filtered = query.size > 0;
  const list = new URLSearchParams(query);
  if (cursor) list.set("cursor", cursor);
  // Runners and projects: only the first page, to know whether one exists, to fill the filters and the Start
  // preview form, and to warn about leftovers. Keys and limits: a failure only hides the picker or the line.
  // Checks: a failure only hides the Get started line.
  const [page, runners, projects, ws, keys, limits, prefill, checks] = await Promise.all([
    apiGet<Page<TaskSummary>>(`/api/tasks${list.size ? `?${list}` : ""}`),
    apiGet<RunnerPage>("/api/runners"),
    apiGet<Page<ProjectSummary>>("/api/projects"),
    activeWorkspace(),
    apiTry<Page<AgentKey>>("/api/agent-keys"),
    apiTry<TaskLimitsView>("/api/task-limits"),
    startNew ? loadPrefill(sp.from) : undefined,
    apiTry<SetupChecks>("/api/setup/checks"),
  ]);
  const manage = canManage(ws);
  const empty = page.items.length === 0 && !cursor && !filtered;
  // Usable runners (contracts m4 §5.3): the workspace's own, and the install's when it allows them.
  const noRunner = !hasUsableRunner(runners);
  const full = runnersFull(runners);
  const waitingForSlot = full && page.items.some((t) => t.state === "queued");
  const leftovers = manage ? runners.items.reduce((n, r) => n + (r.leftovers?.length ?? 0), 0) : 0;
  const view = limits.ok ? limits.data : undefined;
  // The page renders the button in one of two places; only one asks for the dialog to open.
  const start = (initial?: { open: true; prefill?: DuplicatePrefill }) => (
    <StartPreview
      projects={projects.items}
      moreProjects={Boolean(projects.next_cursor)}
      keys={keys.ok ? (keys.data?.items ?? []) : undefined}
      instance={view?.instance}
      runners={runners}
      initial={initial}
    />
  );
  const initial = startNew ? ({ open: true, prefill } as const) : undefined;
  // Server component: rendered once per request, so reading the clock here is stable.
  // eslint-disable-next-line react/purity
  const now = Date.now();

  return (
    <>
      <PageHeader
        title="Tasks"
        description="Live previews of a project's repo at one commit, run by your workspace's runner."
        meta={
          view ? (
            <p className="text-sm text-muted-foreground tabular-nums">
              {view.usage.running} {view.usage.running === 1 ? "slot" : "slots"} in use · {formatMiB(view.usage.memory_mib)} of{" "}
              {view.workspace.max_memory_mib === null ? "no limit" : formatMiB(view.workspace.max_memory_mib)}
              {" · "}
              <Link href="/settings/limits">Task limits</Link>
            </p>
          ) : null
        }
      >
        {empty ? null : (
          <div className="flex flex-wrap gap-2">
            <Button asChild variant="outline">
              <Link href="/settings/runners" className="hover:no-underline">
                <Server aria-hidden />
                Runners
              </Link>
            </Button>
            {start(initial)}
          </div>
        )}
      </PageHeader>

      {checks.ok && checks.data && !checks.data.ready ? (
        <p className="alert-warning mb-4">
          <ListChecks aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
          <span>
            Setup is not finished yet, so previews may not start. <Link href="/get-started">See what is left in Get started</Link>
          </span>
        </p>
      ) : null}

      {noRunner && !empty ? (
        <p className="alert-warning mb-4">
          <span>
            No runner is set up, so new previews cannot start.{" "}
            <Link href="/settings/runners">{canManage(ws) ? "Add a runner" : "See runners"}</Link>
          </span>
        </p>
      ) : null}

      {waitingForSlot ? (
        <p className="alert-warning mb-4">
          <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
          <span>
            Queued tasks are waiting because every runner is full. A preview that failed after it was ready keeps its slot until you delete it.{" "}
            <Link href="/tasks?state=failed">See failed tasks</Link>
          </span>
        </p>
      ) : null}

      {leftovers > 0 ? (
        <p className="alert-warning mb-4">
          <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
          <span>
            {leftovers === 1 ? "A runner found 1 leftover" : `Runners found ${leftovers} leftovers`} that no task explains. shiplog never deletes them.{" "}
            <Link href="/settings/runners">Check them in Settings → Runners</Link>
          </span>
        </p>
      ) : null}

      {empty ? null : (
        <form method="get" aria-label="Filter tasks" className="card-base mb-4 flex flex-wrap items-end gap-3 p-4">
          <SelectField
            name="project"
            label="Project"
            value={filters.project}
            options={[{ value: "", label: "Any project" }, ...projects.items.map((p) => ({ value: p.slug, label: p.name }))]}
          />
          <SelectField name="state" label="State" value={filters.state} options={STATES} />
          <SelectField name="type" label="Type" value={filters.type} options={TYPES} />
          <SelectField name="agent" label="Agent" value={filters.agent} options={AGENTS} />
          <div className="flex w-full gap-2 sm:w-auto">
            <Button type="submit" variant="outline" className="flex-1 sm:flex-none">
              Filter
            </Button>
            {filtered ? (
              <Button asChild variant="ghost" className="flex-1 sm:flex-none">
                <Link href="/tasks" className="hover:no-underline">
                  <FilterX aria-hidden />
                  Clear
                </Link>
              </Button>
            ) : null}
          </div>
        </form>
      )}

      {empty ? (
        <div className="card-base">
          <EmptyState
            icon={<Rocket />}
            title="Start your first preview"
            action={
              <>
                {start(initial)}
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
                <th scope="col">Type</th>
                <th scope="col">PR</th>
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
                    <span className="flex flex-col items-end gap-1 sm:items-start">
                      <TaskStateChip state={t.state} detail={t.detail} runnersFull={full} />
                      {sleptTooLong(t, now) ? (
                        <span className="chip chip-warning" title={ASK_DELETE_TEXT}>
                          <Moon aria-hidden className="size-3" />
                          Slept 14 days
                        </span>
                      ) : null}
                    </span>
                  </td>
                  <td data-label="Repo" className="min-w-0">
                    <RepoRef repo={t.repo} gitRef={t.ref} />
                  </td>
                  <td data-label="Type">
                    <span className="flex flex-col items-end sm:items-start">
                      <span className={t.kind === "task" && t.type === "full" ? "" : "font-medium"}>
                        {/* A PR preview has no agent: its PR names it (contract m5 §8). */}
                        {t.kind === "pr" && t.pr_number !== null ? `PR #${t.pr_number}` : taskTypeLabel(t)}
                      </span>
                      <span className="text-xs text-muted-foreground tabular-nums">
                        {formatMiB(t.memory_mib)}
                        {t.agent ? ` with ${AGENT_NAME[t.agent] ?? t.agent}` : null}
                      </span>
                    </span>
                  </td>
                  <td data-label="PR">
                    {t.pr_number !== null && t.pr_url ? (
                      // Above the row's stretched link, so it opens the PR, not the task.
                      <a href={t.pr_url} target="_blank" rel="noopener noreferrer" className="touch-target relative z-raised font-mono tabular-nums lg:min-h-0">
                        #{t.pr_number}
                        {t.pr_state && t.pr_state !== "open" ? <span className="ml-1 font-sans text-xs text-muted-foreground">{t.pr_state}</span> : null}
                      </a>
                    ) : (
                      <span className="text-muted-foreground">
                        <span aria-hidden>–</span>
                        <span className="sr-only">None</span>
                      </span>
                    )}
                  </td>
                  <td data-label="Created" className="text-muted-foreground">
                    <RelativeTime iso={t.created_at} />
                    {t.created_by ? <span className="block text-xs">by @{t.created_by.login}</span> : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {page.items.length === 0 ? (
            filtered && !cursor ? (
              <EmptyState
                icon={<FilterX />}
                title="No tasks match these filters"
                action={
                  <Button asChild variant="outline">
                    <Link href="/tasks" className="hover:no-underline">
                      Clear filters
                    </Link>
                  </Button>
                }
              >
                Try another state or type, or clear the filters to see every task.
              </EmptyState>
            ) : (
              <p className="px-4 py-6 text-sm text-muted-foreground">No more tasks.</p>
            )
          ) : null}
        </div>
      )}
      <Pagination basePath={filtered ? `/tasks?${query}` : "/tasks"} cursor={cursor} next={page.next_cursor} />
    </>
  );
}
