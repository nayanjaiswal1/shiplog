import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ArrowLeft, Circle, CircleX, FileCode2, GitPullRequest, History, Moon, TriangleAlert } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { Card } from "@nayanjaiswal1/kit/ui/card";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { RefreshPoller } from "@nayanjaiswal1/kit/ui/refresh-poller";
import { SegmentedTabs } from "@nayanjaiswal1/kit/ui/segmented-tabs";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { DeleteButton } from "@/components/delete-button";
import { RelativeTime } from "@/components/relative-time";
import type { AgentKey, Page, RunnerPage, TaskChanges, TaskDetail, TaskEvent, TaskSummary } from "@/lib/types";
import { deleteTask } from "../actions";
import { UUID } from "../ids";
import { usableKeys } from "../../settings/coding-agents/rules";
import { missingSecretNames } from "../../projects/[slug]/secrets/names";
import { runnersFull } from "../settings-form";
import { ASK_DELETE_TEXT, openable, waking } from "../sleep";
import { RepoRef, TaskStateChip } from "../state";
import { forkWaiting, prChipLabel, prHeaderTitle } from "../pull-request";
import { ChangesList } from "./changes";
import { ChatPanel } from "./chat-panel";
import { TaskDetails } from "./details";
import { MoreMenu } from "./more-menu";
import { CreatePullRequest, PushChangesButton, PushStatus } from "./pull-request";
import { ApproveButton, ApproveCommitButton, ClockTime, KeepButton, OpenPreviewButton } from "./task-actions";

type Params = { params: Promise<{ id: string }> };
type Props = Params & { searchParams: Promise<{ tab?: string }> };

async function loadTask(id: string): Promise<TaskDetail> {
  if (!UUID.test(id)) notFound();
  return apiGet<TaskDetail>(`/api/tasks/${id}`);
}

export async function generateMetadata({ params }: Params): Promise<Metadata> {
  const task = await loadTask((await params).id);
  return { title: task.kind === "pr" && task.pull_request ? prHeaderTitle(task.pull_request.number, task.title) : `#${task.number} ${task.title}` };
}

const LEVEL: Record<TaskEvent["level"], { icon: typeof Circle; className: string; label: string }> = {
  info: { icon: Circle, className: "text-muted-foreground", label: "Info" },
  warn: { icon: TriangleAlert, className: "text-warning", label: "Warning" },
  error: { icon: CircleX, className: "text-destructive", label: "Error" },
};

export default async function TaskPage({ params, searchParams }: Props) {
  const [task, { tab }] = await Promise.all([loadTask((await params).id), searchParams]);
  const deleting = task.desired === "deleted";
  const closed = task.state === "closed";
  const asleep = task.state === "asleep" && !deleting;
  const wakingUp = waking(task.state, task.detail);
  const missingSecrets = task.state === "failed" && task.project ? missingSecretNames(task.detail) : [];
  // Why a queued task waits. A failure only leaves the plain "Queued".
  const runners = task.state === "queued" ? await apiTry<RunnerPage>("/api/runners") : null;
  const full = Boolean(runners?.ok && runners.data && runnersFull(runners.data));
  const approval = task.state === "needs_approval" && task.config && !task.config.approved ? task.config : null;
  const canChat = task.can_message && !deleting && !closed;
  const pr = task.pull_request;
  const isPr = task.kind === "pr";
  // Push and Create PR (contract m5 §8): the agent's work of a task the caller may push, while it is open.
  const hasWork = task.kind === "task" && Boolean(task.agent);
  const canWork = hasWork && task.can_push && !deleting && !closed;
  const changesRes = hasWork ? await apiTry<TaskChanges>(`/api/tasks/${task.id}/changes`) : null;
  const changes = changesRes?.ok && changesRes.data ? { ...changesRes.data, changes: changesRes.data.changes ?? [] } : null;
  // The API fixes the branch at the first successful push.
  const branchLocked = Boolean(task.branch) && (Boolean(changes?.pushed_sha) || task.push?.status === "done");
  // Keys for the chat's picker. A failure only hides the picker: the API still chooses a key itself.
  const keys = canChat ? await apiTry<Page<AgentKey>>("/api/agent-keys") : null;
  const pickable = keys?.ok && keys.data ? usableKeys(keys.data.items ?? [], task.project?.slug) : [];
  // "Compare with…": the project's other tasks, newest first (first page). A failure only says so in the menu.
  const siblings = task.project && task.kind === "task" ? await apiTry<Page<TaskSummary>>(`/api/tasks?project=${task.project.slug}`) : null;
  const others = siblings?.ok && siblings.data ? (siblings.data.items ?? []).filter((t) => t.id !== task.id && t.kind === "task") : siblings ? null : [];

  // Today's delete, with the unpushed guard (contract m5 §6); the header and the 14-day banner both offer it.
  const deleteButton =
    task.can_delete && !deleting && !closed ? (
      <DeleteButton
        label="Delete"
        confirm={
          task.kind === "backend"
            ? `Delete shared backend #${task.number}? Its namespace and data are removed. This cannot be undone.`
            : task.unpushed
              ? `Delete with unpushed work? Task #${task.number} has work that was never pushed; it is lost with its namespace. This cannot be undone.`
              : `Delete preview #${task.number}? Its namespace and everything running in it are removed. This cannot be undone.`
        }
        done={`Deleting preview #${task.number}`}
        run={deleteTask.bind(null, task.id, task.unpushed)}
        orElse={{ code: "unpushed", confirm: "Delete with unpushed work?", run: deleteTask.bind(null, task.id, true) }}
      />
    ) : null;
  // An asleep preview opens through the same ticket, which wakes it (contracts m6 §3.4).
  const openButton = deleting || task.kind === "backend" ? null : <OpenPreviewButton id={task.id} ready={openable(task.state)} />;

  const events = (
    <Card as="section" aria-labelledby="events" className="h-fit">
      <div className="card-header">
        <h2 id="events">Events</h2>
        <span className="text-sm text-muted-foreground tabular-nums">{task.events.length}</span>
      </div>
      {task.events.length === 0 ? (
        <EmptyState icon={<History />} title={task.runner ? "No events yet" : "Waiting for a runner"}>
          {task.runner ? "The runner reports each step here as it works." : "The task starts as soon as one of the workspace's runners has a free slot."}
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
  );

  return (
    <>
      {/* Polls every 3 s until closed; RefreshPoller skips ticks while the tab is hidden. */}
      <RefreshPoller active={!closed} intervalMs={3000} />
      <Link href="/tasks" className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Tasks
      </Link>
      <PageHeader
        title={
          isPr && pr ? (
            <a href={pr.url} target="_blank" rel="noopener noreferrer" className="break-words text-foreground">
              {prHeaderTitle(pr.number, task.title)}
            </a>
          ) : (
            task.title
          )
        }
        badge={<TaskStateChip state={task.state} detail={task.detail} runnersFull={full} />}
        icon={<span className="font-mono text-xl text-muted-foreground tabular-nums sm:text-2xl">#{task.number}</span>}
        meta={
          <p className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground">
            <RepoRef repo={task.repo} gitRef={task.ref} />
            <a href={`https://github.com/${task.repo}/commit/${task.commit}`} target="_blank" rel="noopener noreferrer" className="font-mono" title={task.commit}>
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
          {pr && !isPr ? (
            <Button asChild variant="outline">
              <a href={pr.url} target="_blank" rel="noopener noreferrer" className="hover:no-underline">
                <GitPullRequest aria-hidden />
                {prChipLabel(pr)}
              </a>
            </Button>
          ) : null}
          {canWork && !pr ? (
            <CreatePullRequest
              task={{ id: task.id, number: task.number, title: task.title, branch: task.branch, push: task.push }}
              showButton={task.unpushed}
              branchLocked={branchLocked}
            />
          ) : null}
          {canWork && pr && task.unpushed ? <PushChangesButton taskId={task.id} push={task.push} /> : null}
          {task.kind === "task" && task.project ? (
            <MoreMenu taskId={task.id} others={others} moreOthers={Boolean(siblings?.data?.next_cursor)} />
          ) : null}
          {closed ? null : (
            <>
              {deleteButton}
              {/* A shared backend has no public link (contract §5.2). */}
              {openButton}
            </>
          )}
        </div>
      </PageHeader>

      <div className="flex flex-col gap-6">
        <PushStatus taskId={task.id} push={task.push} canRetry={canWork} retryOpensDialog={Boolean(task.push?.open_pr && !pr)} />
        {isPr && forkWaiting(pr) && !closed && !deleting ? (
          <div className="alert-warning flex-wrap">
            <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
            <span className="min-w-0 flex-1 break-words">
              Fork PR: commit <code>{pr.head_sha.slice(0, 7)}</code> waits for approval. Fork PRs get no project secrets.
              {task.can_approve_commit ? null : <span className="block text-muted-foreground">An owner or admin approves it.</span>}
            </span>
            {task.can_approve_commit ? <ApproveCommitButton taskId={task.id} sha={pr.head_sha} /> : null}
          </div>
        ) : null}
        {task.ask_delete && !deleting ? (
          <div className="alert-warning flex-wrap items-center">
            <Moon aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
            <span className="min-w-0 flex-1 break-words">{ASK_DELETE_TEXT}</span>
            <span className="flex gap-2">
              {deleteButton}
              <KeepButton taskId={task.id} />
            </span>
          </div>
        ) : null}
        {asleep ? (
          <Card as="section" aria-labelledby="asleep" className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:justify-between">
            <div className="flex min-w-0 items-start gap-3">
              <Moon aria-hidden className="mt-0.5 size-5 shrink-0 text-muted-foreground" />
              <div className="flex min-w-0 flex-col gap-1">
                <h2 id="asleep" className="text-sm font-medium">
                  {wakingUp ? "Waking up" : "Asleep"}
                </h2>
                <p className="text-sm text-muted-foreground">
                  {wakingUp ? (
                    "Its services are starting again. The preview opens in about 30 seconds."
                  ) : task.asleep_since ? (
                    <>
                      Asleep since <ClockTime iso={task.asleep_since} />. Opening the preview wakes it (about 30 seconds).
                    </>
                  ) : (
                    "Opening the preview wakes it (about 30 seconds)."
                  )}
                </p>
              </div>
            </div>
            {openButton}
          </Card>
        ) : null}
        {task.detail && !asleep ? (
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
          {isPr || (closed && !task.agent) ? null : (
            <ChatPanel key={task.id} taskId={task.id} agent={task.agent} canMessage={task.can_message} open={!deleting && !closed} keys={pickable} canSwitch={task.kind === "task"} />
          )}
          <div className={isPr || (closed && !task.agent) ? "contents" : "flex min-w-0 flex-col gap-6"}>
          {hasWork ? (
            <SegmentedTabs
              label="Task activity"
              param="tab"
              initial={tab}
              tabs={[
                { id: "events", label: "Events", content: events },
                {
                  id: "changes",
                  label: "Changes",
                  content: (
                    <Card as="section" aria-labelledby="changes" className="h-fit overflow-hidden">
                      <div className="card-header">
                        <h2 id="changes">Changes</h2>
                        {changes ? <span className="text-sm text-muted-foreground tabular-nums">{changes.changes.length}{changes.truncated ? "+" : ""}</span> : null}
                      </div>
                      <ChangesList result={changes ? { ok: true, data: changes } : { ok: false, error: changesRes?.error ?? "Could not load the changes." }} />
                    </Card>
                  ),
                },
              ]}
            />
          ) : (
            events
          )}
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
                  {task.state === "failed"
                    ? "It failed before it was ready, so its slot was freed. It queues again by itself when you change the project's secrets."
                    : "Not picked up yet."}{" "}
                  <Link href="/settings/runners">See runners</Link>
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
