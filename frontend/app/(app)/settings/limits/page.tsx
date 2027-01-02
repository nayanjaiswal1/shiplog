import type { Metadata } from "next";
import { Users } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { DeleteButton } from "@/components/delete-button";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import type { Page, PersonLimits, TaskLimits, TaskLimitsView, TaskUsage, WorkspaceDetail } from "@/lib/types";
import { formatMiB } from "../../tasks/labels";
import { removePersonLimits } from "./actions";
import { InstallRunnersSwitch } from "./install-runners-switch";
import { PersonLimitsDialog, WorkspaceLimitsForm } from "./limits-form";

export const metadata: Metadata = { title: "Task limits" };

const count = (n: number | null) => (n === null ? "no limit" : String(n));
const memory = (n: number | null) => (n === null ? "no limit" : formatMiB(n));

/** "2 of 5" lines for usage against limits. */
function UsageLines({ usage, limits }: { usage: TaskUsage; limits: TaskLimits | Omit<TaskLimits, "max_queued"> }) {
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-sm tabular-nums">
      <dt className="text-muted-foreground">Slots in use</dt>
      <dd>
        {usage.running} of {count(limits.max_running)}
      </dd>
      <dt className="text-muted-foreground">Memory</dt>
      <dd>
        {formatMiB(usage.memory_mib)} of {memory(limits.max_memory_mib)}
      </dd>
      <dt className="text-muted-foreground">Queued</dt>
      <dd>{"max_queued" in limits ? `${usage.queued} of ${count(limits.max_queued)}` : `${usage.queued} waiting`}</dd>
    </dl>
  );
}

export default async function TaskLimitsPage({ searchParams }: { searchParams: Promise<{ cursor?: string }> }) {
  const { cursor } = await searchParams;
  const [view, people] = await Promise.all([
    apiGet<TaskLimitsView>("/api/task-limits"),
    apiGet<Page<PersonLimits>>(`/api/task-limits/people${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`),
  ]);
  const items = people.items ?? [];
  // Members to add: the workspace holds at most max_members, so one read lists them all.
  // ponytail: only people on this page are left out; adding someone listed on a later page edits their row (PUT upserts).
  const ws = view.can_edit ? await apiGet<WorkspaceDetail>("/api/workspace") : null;
  const listed = new Set(items.map((p) => p.user.id));
  const addable = (ws?.members ?? []).filter((m) => !listed.has(m.user_id)).map((m) => ({ id: m.user_id, login: m.login }));
  const empty = items.length === 0 && !cursor;

  return (
    <>
      <PageHeader
        title="Task limits"
        description="How many tasks run at once and how much memory they use, for the whole workspace and for each person. A task waits in the queue until it fits."
      >
        {view.can_edit ? <PersonLimitsDialog members={addable} /> : null}
      </PageHeader>

      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <section aria-labelledby="ws-limits" className="card-base min-w-0">
          <div className="card-header">
            <h2 id="ws-limits">Workspace</h2>
          </div>
          <div className="flex flex-col gap-4 p-4">
            <UsageLines usage={view.usage} limits={{ max_running: view.workspace.max_running, max_memory_mib: view.workspace.max_memory_mib }} />
            {view.can_edit ? (
              <WorkspaceLimitsForm initial={view.workspace} instanceQueued={view.instance.max_queued} />
            ) : (
              <p className="text-sm text-muted-foreground">
                Waiting tasks per person: {view.workspace.max_queued ?? view.instance.max_queued}. Owners and admins change these limits.
              </p>
            )}
          </div>
        </section>

        <section aria-labelledby="shared-runners" className="card-base min-w-0 lg:col-span-2 lg:row-start-2">
          <div className="card-header">
            <h2 id="shared-runners">Use the install&rsquo;s shared runners</h2>
          </div>
          <div className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:justify-between">
            <p className="text-sm text-muted-foreground">
              Runners an install admin shares with every workspace may take this workspace&rsquo;s tasks. Turning it off leaves tasks they already run
              where they are.
            </p>
            {view.can_edit ? (
              <InstallRunnersSwitch enabled={view.install_runners !== false} />
            ) : (
              <p className="shrink-0 text-sm font-medium">{view.install_runners !== false ? "On" : "Off"}</p>
            )}
          </div>
        </section>

        <aside aria-labelledby="my-limits" className="card-base h-fit lg:row-start-1">
          <div className="card-header">
            <h2 id="my-limits">Yours</h2>
          </div>
          <div className="flex flex-col gap-3 p-4">
            <UsageLines usage={view.mine.usage} limits={view.mine.limits} />
            <p className="text-sm text-muted-foreground">
              One task may use up to {formatMiB(view.instance.max_memory_mib)} of memory and {formatMiB(view.instance.max_disk_mib)} of disk; by default{" "}
              {formatMiB(view.instance.default_memory_mib)} and {formatMiB(view.instance.default_disk_mib)}.
            </p>
          </div>
        </aside>
      </div>

      <section aria-labelledby="people" className="card-base mt-6 min-w-0 overflow-hidden">
        <div className="card-header">
          <h2 id="people">People</h2>
        </div>
        {empty ? (
          <EmptyState icon={<Users />} title="No one has their own limits" action={view.can_edit ? <PersonLimitsDialog members={addable} /> : undefined}>
            {view.can_edit
              ? "Everyone shares the workspace's limits. Add a person to give them their own running, memory and queue limits."
              : "Everyone shares the workspace's limits."}
          </EmptyState>
        ) : items.length === 0 ? (
          <p className="px-4 py-6 text-sm text-muted-foreground">No more people.</p>
        ) : (
          <div className="table-cards">
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">Person</th>
                  <th scope="col">Slots in use</th>
                  <th scope="col">Memory</th>
                  <th scope="col">Queued</th>
                  <th scope="col">Changed</th>
                  {view.can_edit ? (
                    <th scope="col">
                      <span className="sr-only">Actions</span>
                    </th>
                  ) : null}
                </tr>
              </thead>
              <tbody>
                {items.map((p) => (
                  <tr key={p.user.id}>
                    <td className="min-w-0">
                      <span className="truncate font-medium">@{p.user.login}</span>
                    </td>
                    <td data-label="Slots in use" className="tabular-nums">
                      {p.usage.running} of {count(p.limits.max_running)}
                    </td>
                    <td data-label="Memory" className="tabular-nums">
                      {formatMiB(p.usage.memory_mib)} of {memory(p.limits.max_memory_mib)}
                    </td>
                    <td data-label="Queued" className="tabular-nums">
                      {p.usage.queued} of {p.limits.max_queued === null ? "default" : p.limits.max_queued}
                    </td>
                    <td data-label="Changed" className="text-muted-foreground">
                      <RelativeTime iso={p.updated_at} />
                    </td>
                    {view.can_edit ? (
                      <td className="text-right">
                        <span className="inline-flex flex-wrap justify-end gap-2">
                          <PersonLimitsDialog userId={p.user.id} login={p.user.login} initial={p.limits} />
                          <DeleteButton
                            label="Remove"
                            confirm={`Remove @${p.user.login}'s own limits? The workspace's limits apply to them again.`}
                            done={`Removed @${p.user.login}'s limits`}
                            run={removePersonLimits.bind(null, p.user.id)}
                          />
                        </span>
                      </td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      <Pagination basePath="/settings/limits" cursor={cursor} next={people.next_cursor} />
    </>
  );
}
