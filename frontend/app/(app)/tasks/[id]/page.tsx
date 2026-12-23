import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ArrowLeft, Circle, CircleX, FileCode2, History, TriangleAlert } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { Card } from "@nayanjaiswal1/kit/ui/card";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { RefreshPoller } from "@nayanjaiswal1/kit/ui/refresh-poller";
import { DeleteButton } from "@/components/delete-button";
import { RelativeTime } from "@/components/relative-time";
import type { AgentKey, Page, TaskDetail, TaskEvent, TaskSummary } from "@/lib/types";
import { deleteTask } from "../actions";
import { UUID } from "../ids";
import { usableKeys } from "../../settings/coding-agents/rules";
import { missingSecretNames } from "../../projects/[slug]/secrets/names";
import { RepoRef, TaskStateChip } from "../state";
import { ChatPanel } from "./chat-panel";
import { TaskDetails } from "./details";
import { MoreMenu } from "./more-menu";
import { ApproveButton, OpenPreviewButton } from "./task-actions";

type Params = { params: Promise<{ id: string }> };

async function loadTask(id: string): Promise<TaskDetail> {
  if (!UUID.test(id)) notFound();
  return apiGet<TaskDetail>(`/api/tasks/${id}`);
}

export async function generateMetadata({ params }: Params): Promise<Metadata> {
  const task = await loadTask((await params).id);
  return { title: `#${task.number} ${task.title}` };
}

const LEVEL: Record<TaskEvent["level"], { icon: typeof Circle; className: string; label: string }> = {
  info: { icon: Circle, className: "text-muted-foreground", label: "Info" },
  warn: { icon: TriangleAlert, className: "text-warning", label: "Warning" },
  error: { icon: CircleX, className: "text-destructive", label: "Error" },
};

export default async function TaskPage({ params }: Params) {
  const task = await loadTask((await params).id);
  const deleting = task.desired === "deleted";
  const closed = task.state === "closed";
  const missingSecrets = task.state === "failed" && task.project ? missingSecretNames(task.detail) : [];
  const approval = task.state === "needs_approval" && task.config && !task.config.approved ? task.config : null;
  const canChat = task.can_message && !deleting && !closed;
  // Keys for the chat's picker. A failure only hides the picker: the API still chooses a key itself.
  const keys = canChat ? await apiTry<Page<AgentKey>>("/api/agent-keys") : null;
  const pickable = keys?.ok && keys.data ? usableKeys(keys.data.items ?? [], task.project?.slug) : [];
  // "Compare with…": the project's other tasks, newest first (first page). A failure only says so in the menu.
  const siblings = task.project && task.kind === "task" ? await apiTry<Page<TaskSummary>>(`/api/tasks?project=${task.project.slug}`) : null;
  const others = siblings?.ok && siblings.data ? (siblings.data.items ?? []).filter((t) => t.id !== task.id && t.kind === "task") : siblings ? null : [];

  return (
    <>
      {/* Polls every 3 s until closed; RefreshPoller skips ticks while the tab is hidden. */}
      <RefreshPoller active={!closed} intervalMs={3000} />
      <Link href="/tasks" className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Tasks
      </Link>
      <PageHeader
        title={task.title}
        badge={<TaskStateChip state={task.state} />}
        icon={<span className="font-mono text-xl text-muted-foreground tabular-nums sm:text-2xl">#{task.number}</span>}
        meta={
          <p className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground">
            <RepoRef repo={task.repo} gitRef={task.ref} />
            <a href={`https://github.com/${task.repo}/commit/${task.commit}`} target="_blank" rel="noreferrer" className="font-mono" title={task.commit}>
              {task.commit.slice(0, 7)}
            </a>
            {task.project ? <Link href={`/projects/${task.project.slug}`}>{task.project.name}</Link> : <span>Deleted project</span>}
            <span>
              Started <RelativeTime iso={task.created_at} />
              {task.created_by ? ` by @${task.created_by.login}` : null}
            </span>
          </p>
        }
      >
        <div className="flex flex-wrap gap-2">
          {task.kind === "task" && task.project ? (
            <MoreMenu taskId={task.id} others={others} moreOthers={Boolean(siblings?.data?.next_cursor)} />
          ) : null}
          {closed ? null : (
            <>
            {task.can_delete && !deleting ? (
              <DeleteButton
                label="Delete"
                confirm={
                  task.kind === "backend"
                    ? `Delete shared backend #${task.number}? Its namespace and data are removed. This cannot be undone.`
                    : `Delete preview #${task.number}? Its namespace and everything running in it are removed. This cannot be undone.`
                }
                done={`Deleting preview #${task.number}`}
                run={deleteTask.bind(null, task.id)}
              />
            ) : null}
            {/* A shared backend has no public link (contract §5.2). */}
            {deleting || task.kind === "backend" ? null : <OpenPreviewButton id={task.id} ready={task.state === "ready"} />}
            </>
          )}
        </div>
      </PageHeader>

      <div className="flex flex-col gap-6">
        {task.detail ? (
          <p className={task.state === "failed" ? "alert-error break-words" : "break-words text-sm text-muted-foreground"}>
            {task.detail}
            {missingSecrets.length && task.project ? (
              <>
                {" "}
                <Link href={`/projects/${task.project.slug}/secrets`} className="font-medium underline underline-offset-2">
                  Open {task.project.name} secrets
                </Link>
              </>
            ) : null}
          </p>
        ) : null}
        {deleting && !closed ? <p className="text-sm text-muted-foreground">Delete requested. The runner is removing the preview.</p> : null}

        {approval ? (
          <Card as="section" aria-labelledby="config" className="overflow-hidden">
            <div className="card-header">
              <h2 id="config" className="flex items-center gap-2">
                <FileCode2 aria-hidden className="size-4" />
                .shiplog/preview.yml
              </h2>
              <span className="min-w-0 truncate font-mono text-xs text-muted-foreground" title={approval.sha256}>
                sha256 {approval.sha256.slice(0, 12)}
              </span>
            </div>
            <div className="flex flex-col gap-3 p-4">
              <p className="text-sm text-muted-foreground">
                This file says what runs in the preview. Nothing starts until an owner or admin approves this exact version for the project.
              </p>
              <pre className="max-h-96">
                <code>{approval.body}</code>
              </pre>
              {task.can_approve && task.project ? (
                <div>
                  <ApproveButton taskId={task.id} slug={task.project.slug} sha256={approval.sha256} />
                </div>
              ) : (
                <p className="alert-warning">Waiting for an admin to approve.</p>
              )}
            </div>
          </Card>
        ) : null}

        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_22rem]">
          {closed && !task.agent ? null : (
            <ChatPanel key={task.id} taskId={task.id} agent={task.agent} canMessage={task.can_message} open={!deleting && !closed} keys={pickable} />
          )}
          <div className={closed && !task.agent ? "contents" : "flex min-w-0 flex-col gap-6"}>
          <Card as="section" aria-labelledby="events" className="h-fit">
            <div className="card-header">
              <h2 id="events">Events</h2>
              <span className="text-sm text-muted-foreground tabular-nums">{task.events.length}</span>
            </div>
            {task.events.length === 0 ? (
              <EmptyState icon={<History />} title={task.runner ? "No events yet" : "Waiting for a runner"}>
                {task.runner ? "The runner reports each step here as it works." : "The task starts as soon as one of the workspace's runners picks it up."}
              </EmptyState>
            ) : (
              <ol className="timeline px-4 py-3" aria-live="polite">
                {task.events.map((e) => {
                  const l = LEVEL[e.level];
                  return (
                    <li key={e.id} className="flex gap-3 py-2">
                      <span className={`timeline-node ${l.className}`}>
                        <l.icon aria-hidden className="size-3" />
                        <span className="sr-only">{l.label}</span>
                      </span>
                      <div className="flex min-w-0 flex-col">
                        <span className="whitespace-pre-wrap break-words text-sm">{e.message}</span>
                        <span className="text-xs text-muted-foreground">
                          <RelativeTime iso={e.at} />
                        </span>
                      </div>
                    </li>
                  );
                })}
              </ol>
            )}
          </Card>

          <Card as="section" aria-labelledby="runner" className="h-fit">
            <div className="card-header">
              <h2 id="runner">Runner</h2>
            </div>
            <div className="p-4 text-sm">
              {task.runner ? (
                <p className="flex min-w-0 items-center gap-2">
                  <span className="truncate font-medium">{task.runner.name}</span>
                  <span className={`chip ${task.runner.online ? "chip-success" : "chip-muted"}`}>
                    <span aria-hidden className="size-1.5 rounded-pill bg-current" />
                    {task.runner.online ? "Online" : "Offline"}
                  </span>
                </p>
              ) : (
                <p className="text-muted-foreground">
                  Not picked up yet. <Link href="/settings/runners">See runners</Link>
                </p>
              )}
            </div>
          </Card>
          </div>
        </div>

        <TaskDetails task={task} />
      </div>
    </>
  );
}
