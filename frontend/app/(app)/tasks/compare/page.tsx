import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ArrowLeft, FileDiff, GitCompareArrows } from "lucide-react";
import { apiTry } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Card } from "@nayanjaiswal1/kit/ui/card";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import type { CompareSide, TaskCompareResult } from "@/lib/types";
import { UUID } from "../ids";
import { sourceLabel } from "../labels";
import { openable } from "../sleep";
import { RepoRef, TaskStateChip } from "../state";
import { formatSeconds, mergeFiles, settingsDiff } from "./compare";
import { Previews } from "./previews";

export const metadata: Metadata = { title: "Compare tasks" };

function Problem({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="card-base">
      <EmptyState
        icon={<GitCompareArrows />}
        title={title}
        action={
          <Button asChild variant="outline">
            <Link href="/tasks" className="hover:no-underline">
              Back to tasks
            </Link>
          </Button>
        }
      >
        {children}
      </EmptyState>
    </div>
  );
}

function SideSummary({ side, label }: { side: CompareSide; label: string }) {
  const t = side.task;
  return (
    <div className="flex min-w-0 flex-col gap-2 p-4">
      <p className="flex min-w-0 flex-wrap items-center gap-2">
        <span className="sr-only">{label}: </span>
        <Link href={`/tasks/${t.id}`} className="flex min-w-0 items-baseline gap-2 font-semibold">
          <span className="font-mono text-xs text-muted-foreground tabular-nums">#{t.number}</span>
          <span className="truncate">{t.title}</span>
        </Link>
        <TaskStateChip state={t.state} />
      </p>
      <RepoRef repo={t.repo} gitRef={t.ref} />
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-sm">
        <dt className="text-muted-foreground">Template</dt>
        <dd className="min-w-0 truncate">{t.template?.name || "None"}</dd>
        <dt className="text-muted-foreground">Agent time</dt>
        <dd className="tabular-nums">{side.turns ? formatSeconds(side.agent_seconds) : "No turns yet"}</dd>
        <dt className="text-muted-foreground">Turns</dt>
        <dd className="tabular-nums">{side.turns}</dd>
      </dl>
    </div>
  );
}

export default async function ComparePage({ searchParams }: { searchParams: Promise<{ a?: string; b?: string }> }) {
  const { a, b } = await searchParams;
  const back = (
    <Link href="/tasks" className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
      <ArrowLeft aria-hidden className="size-4" />
      Tasks
    </Link>
  );
  if (!a || !b || !UUID.test(a) || !UUID.test(b) || a === b) {
    return (
      <>
        {back}
        <PageHeader title="Compare tasks" />
        <Problem title="Pick two different tasks">Open a task and choose More → Compare with… to compare it with another task of its project.</Problem>
      </>
    );
  }
  const res = await apiTry<TaskCompareResult>(`/api/tasks/compare?a=${a}&b=${b}`);
  if (res.status === 404) notFound();
  if (!res.ok || !res.data) {
    return (
      <>
        {back}
        <PageHeader title="Compare tasks" />
        <Problem title="These tasks cannot be compared">{res.error ?? "Could not load the comparison. Try again."}</Problem>
      </>
    );
  }
  const { a: x, b: y } = res.data;
  const files = mergeFiles(x.files ?? [], y.files ?? []);
  const diff = settingsDiff(x.task, y.task);
  const names = (s: CompareSide) => ({ template: s.task.template });
  const side = (t: CompareSide["task"]) => ({
    id: t.id,
    number: t.number,
    title: t.title,
    ready: openable(t.state),
    previewable: t.kind === "task" && t.desired !== "deleted" && t.state !== "closed",
  });

  return (
    <>
      {back}
      <PageHeader
        title={`Compare #${x.task.number} and #${y.task.number}`}
        description={x.task.project ? `Two tasks of ${x.task.project.name}.` : undefined}
      />
      <div className="flex flex-col gap-6">
        <Card as="section" aria-label="Tasks" className="grid min-w-0 divide-y divide-border md:grid-cols-2 md:divide-x md:divide-y-0">
          <SideSummary side={x} label="First task" />
          <SideSummary side={y} label="Second task" />
        </Card>

        <Previews a={side(x.task)} b={side(y.task)} />

        <Card as="section" aria-labelledby="files" className="min-w-0 overflow-hidden">
          <div className="card-header">
            <h2 id="files">Changed files</h2>
            <span className="text-sm text-muted-foreground tabular-nums">{files.length}</span>
          </div>
          {files.length === 0 ? (
            <EmptyState icon={<FileDiff />} title="No changed files yet">
              Files appear here as each task&rsquo;s agent changes them.
            </EmptyState>
          ) : (
            <div className="table-cards">
              <table className="data-table">
                <thead>
                  <tr>
                    <th scope="col">File</th>
                    <th scope="col">#{x.task.number}</th>
                    <th scope="col">#{y.task.number}</th>
                  </tr>
                </thead>
                <tbody>
                  {files.map((f) => (
                    <tr key={f.path}>
                      <td className="min-w-0">
                        <span className="flex min-w-0 flex-col gap-1">
                          <code className="break-all text-xs">{f.path}</code>
                          {f.a === 0 || f.b === 0 ? (
                            <span className="chip chip-warning self-start">Only in #{f.a ? x.task.number : y.task.number}</span>
                          ) : null}
                        </span>
                      </td>
                      <td data-label={`#${x.task.number}`} className="tabular-nums">
                        {f.a ? (f.a === 1 ? "1 change" : `${f.a} changes`) : "—"}
                      </td>
                      <td data-label={`#${y.task.number}`} className="tabular-nums">
                        {f.b ? (f.b === 1 ? "1 change" : `${f.b} changes`) : "—"}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {x.files_more || y.files_more ? (
            <p className="px-4 py-3 text-sm text-muted-foreground">Only the first 500 files of each task are listed.</p>
          ) : null}
          <p className="border-t border-border px-4 py-3 text-xs text-muted-foreground">
            From the files the agent changed; a file changed by a shell command is not listed.
          </p>
        </Card>

        <Card as="section" aria-labelledby="settings" className="min-w-0 overflow-hidden">
          <div className="card-header">
            <h2 id="settings">Settings that differ</h2>
            <span className="text-sm text-muted-foreground tabular-nums">{diff.length}</span>
          </div>
          {diff.length === 0 ? (
            <p className="px-4 py-6 text-sm text-muted-foreground">Both tasks ran with the same settings.</p>
          ) : (
            <div className="table-cards">
              <table className="data-table">
                <thead>
                  <tr>
                    <th scope="col">Setting</th>
                    <th scope="col">#{x.task.number}</th>
                    <th scope="col">#{y.task.number}</th>
                  </tr>
                </thead>
                <tbody>
                  {diff.map((d) => (
                    <tr key={d.key}>
                      <td className="font-medium">{d.label}</td>
                      <td data-label={`#${x.task.number}`} className="min-w-0">
                        <span className="flex min-w-0 flex-col items-end sm:items-start">
                          <span className="whitespace-pre-wrap break-words">{d.a}</span>
                          {d.aSource ? <span className="text-xs text-muted-foreground">{sourceLabel(d.aSource, names(x))}</span> : null}
                        </span>
                      </td>
                      <td data-label={`#${y.task.number}`} className="min-w-0">
                        <span className="flex min-w-0 flex-col items-end sm:items-start">
                          <span className="whitespace-pre-wrap break-words">{d.b}</span>
                          {d.bSource ? <span className="text-xs text-muted-foreground">{sourceLabel(d.bSource, names(y))}</span> : null}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      </div>
    </>
  );
}
