import type { Metadata } from "next";
import { Server, TriangleAlert } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { DeleteButton } from "@/components/delete-button";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import { APP_URL } from "@/lib/app-url";
import type { Page, Runner, RunnerServers } from "@/lib/types";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { deleteRunner } from "../../tasks/actions";
import { formatMiB, RESOURCE_LABEL } from "../../tasks/labels";
import { AddRunnerForm } from "./add-runner-form";

export const metadata: Metadata = { title: "Runners" };

function serversText(s: RunnerServers | undefined): string {
  const parts: string[] = [];
  if (s?.postgres_major) {
    const n = s.postgres_extensions?.length ?? 0;
    parts.push(`Postgres ${s.postgres_major} (${n === 1 ? "1 extension" : `${n} extensions`})`);
  } else parts.push("No shared Postgres");
  parts.push(s?.minio ? "MinIO" : "no MinIO");
  return parts.join(", ");
}

export default async function RunnersPage({ searchParams }: { searchParams: Promise<{ cursor?: string }> }) {
  const { cursor } = await searchParams;
  const [page, ws] = await Promise.all([
    apiGet<Page<Runner>>(`/api/runners${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`),
    activeWorkspace(),
  ]);
  const manage = canManage(ws);
  const empty = page.items.length === 0 && !cursor;

  const list = (
    <section aria-labelledby="runners" className="card-base min-w-0 overflow-hidden">
      <div className="card-header">
        <h2 id="runners">Runners</h2>
      </div>
      {empty ? (
        <EmptyState icon={<Server />} title="No runners yet">
          {manage
            ? "Add a runner, then install it in a Kubernetes cluster with the token it shows. Previews start once it is online."
            : `A runner runs this workspace's previews. Ask an owner or admin of ${ws.name} to add one.`}
        </EmptyState>
      ) : page.items.length === 0 ? (
        <p className="px-4 py-6 text-sm text-muted-foreground">No more runners.</p>
      ) : (
        <div className="table-cards">
          <table className="data-table">
            <thead>
              <tr>
                <th scope="col">Runner</th>
                <th scope="col">Status</th>
                <th scope="col">Open tasks</th>
                <th scope="col">Memory</th>
                <th scope="col">Servers</th>
                <th scope="col">Last seen</th>
                {manage ? (
                  <th scope="col">
                    <span className="sr-only">Actions</span>
                  </th>
                ) : null}
              </tr>
            </thead>
            <tbody>
              {page.items.map((r) => (
                <tr key={r.id}>
                  <td>
                    <span className="flex min-w-0 flex-col">
                      <span className="truncate font-medium">{r.name}</span>
                      <span className="truncate font-mono text-xs text-muted-foreground">sl-{r.instance}-</span>
                    </span>
                  </td>
                  <td data-label="Status">
                    <span className="flex flex-col items-end gap-0.5 sm:items-start">
                      <span className={`chip ${r.online ? "chip-success" : "chip-muted"}`}>
                        <span aria-hidden className="size-1.5 rounded-pill bg-current" />
                        {r.online ? "Online" : r.last_seen_at ? "Offline" : "Not installed"}
                      </span>
                      {r.version ? <span className="font-mono text-xs text-muted-foreground">{r.version}</span> : null}
                    </span>
                  </td>
                  <td data-label="Open tasks" className="tabular-nums">
                    {r.open_tasks} of {r.max_tasks}
                  </td>
                  <td data-label="Memory" className="tabular-nums">
                    <span className="flex flex-col items-end sm:items-start">
                      <span>
                        {formatMiB(r.memory_in_use_mib)} of {r.max_memory_mib ? formatMiB(r.max_memory_mib) : "no limit"}
                      </span>
                      <span className="text-xs text-muted-foreground">{r.task_memory_mib ? `${formatMiB(r.task_memory_mib)} per task` : "No per-task limit"}</span>
                    </span>
                  </td>
                  <td data-label="Servers" className="text-muted-foreground">
                    <span title={r.servers?.postgres_extensions?.join(", ") || undefined}>{serversText(r.servers)}</span>
                  </td>
                  <td data-label="Last seen" className="text-muted-foreground">
                    {r.last_seen_at ? <RelativeTime iso={r.last_seen_at} /> : "Never"}
                  </td>
                  {manage ? (
                    <td className="text-right">
                      {r.open_tasks > 0 ? (
                        <span className="text-xs text-muted-foreground">Delete its open tasks first</span>
                      ) : (
                        <DeleteButton
                          label="Delete"
                          confirm={`Delete ${r.name}? Its token stops working at once. This cannot be undone.`}
                          done={`Deleted ${r.name}`}
                          run={deleteRunner.bind(null, r.id)}
                        />
                      )}
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );

  const withLeftovers = page.items.filter((r) => r.leftovers?.length);
  const leftovers = withLeftovers.length ? (
    <section aria-labelledby="leftovers" className="card-base mt-6 min-w-0 overflow-hidden">
      <div className="card-header">
        <h2 id="leftovers" className="flex items-center gap-2">
          <TriangleAlert aria-hidden className="size-4 text-warning" />
          Leftovers
        </h2>
      </div>
      <p className="px-4 pt-3 text-sm">
        These carry a runner&rsquo;s mark, but no task explains them. shiplog never deletes these. Check each one and remove it by hand.
      </p>
      {withLeftovers.map((r) => (
        <div key={r.id} className="min-w-0">
          <h3 className="px-4 pt-4 text-sm font-medium">{r.name}</h3>
          <div className="table-cards">
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Kind</th>
                  <th scope="col">Task</th>
                </tr>
              </thead>
              <tbody>
                {r.leftovers.map((l) => (
                  <tr key={`${l.kind}/${l.name}`}>
                    <td className="min-w-0">
                      <code className="break-all text-xs">{l.name}</code>
                    </td>
                    <td data-label="Kind">{RESOURCE_LABEL[l.kind] ?? l.kind}</td>
                    <td data-label="Task" className="min-w-0">
                      {l.task_id ? <code className="break-all text-xs">{l.task_id}</code> : <span className="text-muted-foreground">Unknown</span>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      ))}
    </section>
  ) : null;

  return (
    <>
      <PageHeader
        title="Runners"
        description="A runner is a small program in your Kubernetes cluster that runs this workspace's previews. It calls shiplog with its own token; shiplog never calls it."
      />
      {manage ? (
        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_22rem]">
          <div className="min-w-0">{list}</div>
          <AddRunnerForm appUrl={APP_URL} />
        </div>
      ) : (
        list
      )}
      {leftovers}
      <Pagination basePath="/settings/runners" cursor={cursor} next={page.next_cursor} />
    </>
  );
}
