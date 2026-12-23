import Link from "next/link";
import { Card } from "@nayanjaiswal1/kit/ui/card";
import { RelativeTime } from "@/components/relative-time";
import type { TaskDetail, TaskResource } from "@/lib/types";
import { formatMiB, RESOURCE_LABEL } from "../labels";
import { TaskStateChip } from "../state";
import { ChoiceList, SettingRows } from "../task-settings";

const RESOURCE_STATE: Record<TaskResource["state"], string> = { creating: "Creating", created: "Created", deleting: "Deleting", deleted: "Deleted" };

/** The task page's Details: settings and their sources, data choices, use, the shared backend and the cleanup ledger. */
export function TaskDetails({ task }: { task: TaskDetail }) {
  // The runner's code volume is half of the task's disk (contracts m3 §6.6); the disk check compares against it.
  const volume = Math.floor(task.settings.disk_mib / 2);
  const stuck = task.resources.filter((r) => r.stuck).length;
  return (
    <Card as="section" aria-labelledby="details" className="min-w-0 overflow-hidden">
      <div className="card-header">
        <h2 id="details">Details</h2>
        {stuck ? <span className="chip chip-danger">{stuck === 1 ? "1 stuck" : `${stuck} stuck`}</span> : null}
      </div>
      <div className="grid gap-6 p-4 md:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-3">
          <h3 className="text-sm font-medium">Settings</h3>
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-sm">
            <dt className="text-muted-foreground">Template</dt>
            <dd className="min-w-0 truncate">
              {task.template ? task.template.name : <span className="text-muted-foreground">None</span>}
            </dd>
            <dt className="text-muted-foreground">Runner</dt>
            <dd className="min-w-0 truncate">{task.runner ? task.runner.name : <span className="text-muted-foreground">Not picked up yet</span>}</dd>
          </dl>
          <SettingRows settings={task.settings} sources={task.sources} names={{ template: task.template }} />
          <p className="text-sm text-muted-foreground tabular-nums">
            Files use {formatMiB(task.disk_used_mib)} of its {formatMiB(volume)} code volume; it may use up to {formatMiB(task.settings.memory_mib)} of memory.
          </p>
          {task.backend ? (
            <p className="flex flex-wrap items-center gap-2 text-sm">
              Backend and data from{" "}
              <Link href={`/tasks/${task.backend.id}`} className="font-medium">
                shared backend #{task.backend.number}
              </Link>
              <TaskStateChip state={task.backend.state} />
            </p>
          ) : null}
          {task.kind === "backend" ? (
            <p className="text-sm">
              {task.ui_tasks === 1 ? "Used by 1 UI-only task." : `Used by ${task.ui_tasks} UI-only tasks.`}
              {task.ui_tasks > 0 ? <span className="block text-muted-foreground">Delete them first to delete this backend.</span> : null}
            </p>
          ) : null}
        </div>
        <div className="flex min-w-0 flex-col gap-3">
          <h3 className="text-sm font-medium">Data</h3>
          {task.choices.length ? (
            <ChoiceList choices={task.choices} />
          ) : (
            <p className="text-sm text-muted-foreground">The runner lists where the data lives once it plans the task.</p>
          )}
        </div>
      </div>

      <div className="border-t border-border">
        <h3 className="px-4 pt-4 text-sm font-medium">Cleanup ledger</h3>
        {task.resources.length === 0 ? (
          <p className="px-4 pt-1 pb-4 text-sm text-muted-foreground">Nothing created yet. The runner records each namespace, database, bucket and login here before it makes it.</p>
        ) : (
          <div className="table-cards">
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Kind</th>
                  <th scope="col">State</th>
                  <th scope="col">Attempts</th>
                </tr>
              </thead>
              <tbody>
                {task.resources.map((r) => (
                  <tr key={`${r.kind}/${r.name}`}>
                    <td className="min-w-0">
                      <span className="flex min-w-0 flex-col gap-1">
                        <code className="break-all text-xs">{r.name}</code>
                        {r.stuck ? (
                          <span className="break-words text-xs text-destructive">
                            Stuck after {r.attempts} attempts. Remove <code className="break-all">{r.name}</code> by hand if it stays.
                            {r.error ? <span className="block whitespace-pre-wrap">{r.error}</span> : null}
                          </span>
                        ) : r.error ? (
                          <span className="whitespace-pre-wrap break-words text-xs text-muted-foreground">{r.error}</span>
                        ) : null}
                      </span>
                    </td>
                    <td data-label="Kind">
                      {RESOURCE_LABEL[r.kind]}
                      {r.shared ? <span className="block text-xs text-muted-foreground">shared server</span> : null}
                    </td>
                    <td data-label="State">
                      <span className="flex flex-col items-end gap-0.5 sm:items-start">
                        <span>{RESOURCE_STATE[r.state]}</span>
                        {r.stuck ? (
                          <span className="chip chip-danger">
                            <span aria-hidden className="size-1.5 rounded-pill bg-current" />
                            Stuck
                          </span>
                        ) : null}
                        <span className="text-xs text-muted-foreground">
                          <RelativeTime iso={r.updated_at} />
                        </span>
                      </span>
                    </td>
                    <td data-label="Attempts" className="tabular-nums">
                      {r.attempts}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </Card>
  );
}
