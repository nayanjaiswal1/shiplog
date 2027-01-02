import type { Metadata } from "next";
import Link from "next/link";
import { Server, TriangleAlert } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { DeleteButton } from "@/components/delete-button";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import { APP_URL } from "@/lib/app-url";
import type { RunnerCheck, RunnerPage, RunnerServers } from "@/lib/types";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { deleteRunner } from "../../tasks/actions";
import { formatMiB, RESOURCE_LABEL } from "../../tasks/labels";
import { AddRunnerForm } from "./add-runner-form";
import { AcceptingButton, EditRunnerDialog } from "./runner-actions";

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

const CHECK: Record<RunnerCheck["status"], { label: string; chip: string }> = {
  "": { label: "Not reported", chip: "chip-muted" },
  pending: { label: "Checking", chip: "chip-muted" },
  ok: { label: "Works", chip: "chip-success" },
  failed: { label: "Failed", chip: "chip-danger" },
  skipped: { label: "Not used", chip: "chip-muted" },
};

/** One check the runner reports about itself (contracts m7 §5); the failure's detail under it. */
function CheckLine({ name, check }: { name: string; check: RunnerCheck | undefined }) {
  const c = CHECK[check?.status ?? ""] ?? CHECK[""];
  return (
    <span className="flex min-w-0 flex-col items-end gap-0.5 sm:items-start">
      <span className="flex flex-wrap items-center justify-end gap-1.5 sm:justify-start">
        <span className="text-xs text-muted-foreground">{name}</span>
        <span className={`chip ${c.chip}`}>{c.label}</span>
      </span>
      {check?.status === "failed" && check.detail ? <span className="max-w-xs text-right text-xs break-words text-destructive sm:text-left">{check.detail}</span> : null}
    </span>
  );
}

export default async function RunnersPage({ searchParams }: { searchParams: Promise<{ cursor?: string }> }) {
  const { cursor } = await searchParams;
  const [page, ws] = await Promise.all([
    apiGet<RunnerPage>(`/api/runners${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`),
    activeWorkspace(),
  ]);
  const manage = canManage(ws);
  const installAdmin = Boolean(page.install_admin);
  const canAdd = manage || installAdmin;
  const actions = page.items.some((r) => r.can_edit);
  const empty = page.items.length === 0 && !cursor;
  const allLabels = [...new Set(page.items.flatMap((r) => r.labels ?? []))].sort();

  const list = (
    <section aria-labelledby="runners" className="card-base min-w-0 overflow-hidden">
      <div className="card-header">
        <h2 id="runners">Runners</h2>
      </div>
      {empty ? (
        <EmptyState icon={<Server />} title="No runners yet">
          {canAdd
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
                <th scope="col">Checks</th>
                <th scope="col">Open tasks</th>
                <th scope="col">Memory</th>
                <th scope="col">Servers</th>
                <th scope="col">Last seen</th>
                {actions ? (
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
                    <span className="flex min-w-0 flex-col gap-1">
                      <span className="flex min-w-0 flex-wrap items-center gap-2">
                        <span className="truncate font-medium">{r.name}</span>
                        {r.shared ? <span className="chip chip-primary">Shared by the install</span> : null}
                      </span>
                      <span className="truncate font-mono text-xs text-muted-foreground">sl-{r.instance}-</span>
                      {r.labels?.length ? (
                        <span className="flex flex-wrap gap-1" aria-label="Labels">
                          {r.labels.map((l) => (
                            <span key={l} className="tag-chip">
                              {l}
                            </span>
                          ))}
                        </span>
                      ) : null}
                    </span>
                  </td>
                  <td data-label="Status">
                    <span className="flex flex-col items-end gap-0.5 sm:items-start">
                      <span className={`chip ${r.online ? "chip-success" : "chip-muted"}`}>
                        <span aria-hidden className="size-1.5 rounded-pill bg-current" />
                        {r.online ? "Online" : r.last_seen_at ? "Offline" : "Not installed"}
                      </span>
                      {r.accepting === false ? (
                        <span className="chip chip-warning">
                          <span aria-hidden className="size-1.5 rounded-pill bg-current" />
                          Takes no new tasks
                        </span>
                      ) : null}
                      {r.version ? <span className="font-mono text-xs text-muted-foreground">{r.version}</span> : null}
                    </span>
                  </td>
                  <td data-label="Checks">
                    <span className="flex flex-col items-end gap-1.5 sm:items-start">
                      <CheckLine name="Network blocking" check={r.checks?.isolation} />
                      <CheckLine name="Data servers" check={r.checks?.data} />
                    </span>
                  </td>
                  <td data-label="Open tasks" className="whitespace-nowrap tabular-nums">
                    {r.open_tasks} of {r.max_tasks}
                  </td>
                  <td data-label="Memory" className="whitespace-nowrap tabular-nums">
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
                  <td data-label="Last seen" className="whitespace-nowrap text-muted-foreground">
                    {r.last_seen_at ? <RelativeTime iso={r.last_seen_at} /> : "Never"}
                  </td>
                  {actions ? (
                    <td className="text-right">
                      {r.can_edit ? (
                        <span className="inline-flex flex-wrap justify-end gap-2">
                          <EditRunnerDialog runner={r} suggestions={allLabels} />
                          <AcceptingButton runner={r} />
                          {r.open_tasks > 0 ? (
                            <span className="self-center text-xs text-muted-foreground">Delete its open tasks first</span>
                          ) : (
                            <DeleteButton
                              label="Delete"
                              confirm={`Delete ${r.name}? Its token stops working at once. This cannot be undone.`}
                              done={`Deleted ${r.name}`}
                              run={deleteRunner.bind(null, r.id)}
                            />
                          )}
                        </span>
                      ) : r.shared ? (
                        <span className="text-xs text-muted-foreground">Managed by the install&rsquo;s admins</span>
                      ) : null}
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
      {page.items.some((r) => r.shared) && page.install_runners === false ? (
        <p className="alert-warning mb-4">
          <span>
            This workspace does not use the install&rsquo;s shared runners, so they take none of its tasks. <Link href="/settings/limits">Change it in Task limits</Link>
          </span>
        </p>
      ) : null}
      {canAdd ? (
        <div className="grid gap-6 2xl:grid-cols-[minmax(0,1fr)_22rem]">
          <div className="min-w-0">{list}</div>
          <AddRunnerForm appUrl={APP_URL} manage={manage} installAdmin={installAdmin} labels={allLabels} />
        </div>
      ) : (
        list
      )}
      {leftovers}
      <Pagination basePath="/settings/runners" cursor={cursor} next={page.next_cursor} />
    </>
  );
}
