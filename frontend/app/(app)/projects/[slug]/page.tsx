import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, FileText, FlaskConical, GitCompareArrows, GitMerge, KeyRound, Play, Radio, Tag } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Card } from "@nayanjaiswal1/kit/ui/card";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { RelativeTime } from "@/components/relative-time";
import type { AgentKey, Page, ProjectDetail, RunnerPage, TaskLimitsView } from "@/lib/types";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { hasUsableRunner } from "../../tasks/settings-form";
import { StartPreview } from "../../tasks/start-preview";
import { AddRepoForm } from "./add-repo-form";
import { RemoveRepoButton } from "./remove-repo-button";
import { SyncPanel } from "./sync-panel";

type Params = { params: Promise<{ slug: string }> };

export async function generateMetadata({ params }: Params): Promise<Metadata> {
  const { slug } = await params;
  const { project } = await apiGet<ProjectDetail>(`/api/projects/${encodeURIComponent(slug)}`);
  return { title: project.name };
}

const dateFmt = new Intl.DateTimeFormat("en", { day: "numeric", month: "short", year: "numeric" });

export default async function ProjectPage({ params }: Params) {
  const { slug } = await params;
  // Runners: only the first page, to know whether one exists. Keys fill the Start preview key picker and limits its memory and disk
  // hints; failing to load either only hides them.
  const [{ project, versions, unreleased }, ws, runners, keys, limits] = await Promise.all([
    apiGet<ProjectDetail>(`/api/projects/${encodeURIComponent(slug)}`),
    activeWorkspace(),
    apiGet<RunnerPage>("/api/runners"),
    apiTry<Page<AgentKey>>("/api/agent-keys"),
    apiTry<TaskLimitsView>("/api/task-limits"),
  ]);
  const manage = canManage(ws);
  const [latest, previous] = versions;
  const compareHref = (from: string, to: string) =>
    `/projects/${project.slug}/compare?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`;
  const notesHref = (tag: string) => `/projects/${project.slug}/notes?tag=${encodeURIComponent(tag)}`;

  return (
    <>
      <Link href="/projects" className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        Projects
      </Link>
      <PageHeader title={project.name} description={<p className="font-mono text-sm text-muted-foreground">{project.slug}</p>}>
        <Button variant="outline" asChild>
          <Link href={`/projects/${project.slug}/changes`} className="hover:no-underline">
            <GitMerge aria-hidden />
            What changed
          </Link>
        </Button>
        {latest ? (
          <Button variant="outline" asChild>
            <Link href={notesHref(latest.name)} className="hover:no-underline">
              <FileText aria-hidden />
              Release notes
            </Link>
          </Button>
        ) : null}
        <Button variant="outline" asChild>
          <Link href={`/projects/${project.slug}/tests`} className="hover:no-underline">
            <FlaskConical aria-hidden />
            Tests
          </Link>
        </Button>
        <Button variant="outline" asChild>
          <Link href={`/projects/${project.slug}/secrets`} className="hover:no-underline">
            <KeyRound aria-hidden />
            Preview settings
          </Link>
        </Button>
        {latest && previous ? (
          <Button asChild>
            <Link href={compareHref(previous.name, latest.name)} className="hover:no-underline">
              <GitCompareArrows aria-hidden />
              Compare latest release
            </Link>
          </Button>
        ) : null}
        {hasUsableRunner(runners) ? (
          <StartPreview project={{ slug: project.slug, name: project.name }} keys={keys.ok ? (keys.data?.items ?? []) : undefined} instance={limits.data?.instance} runners={runners} />
        ) : (
          <span className="flex flex-col items-start gap-1">
            <Button disabled aria-describedby="no-runner-hint">
              <Play aria-hidden />
              Start preview
            </Button>
            <span id="no-runner-hint" className="text-xs text-muted-foreground">
              Needs a runner. <Link href="/settings/runners">{manage ? "Add a runner" : "See runners"}</Link>
            </span>
          </span>
        )}
      </PageHeader>

      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <Card as="section" aria-labelledby="releases" className="h-fit">
          <div className="card-header">
            <h2 id="releases">Releases</h2>
            {versions.length ? <span className="text-sm text-muted-foreground tabular-nums">{versions.length} versions</span> : null}
          </div>
          {versions.length === 0 ? (
            <EmptyState icon={<Tag />} title={project.repos.length ? "No version tags yet" : "Add a repo to start"}>
              {project.repos.length
                ? "shiplog reads semver tags such as v1.2.0. Sync after you tag a release."
                : manage
                  ? "Add the repos that ship with this project, then sync their history."
                  : "An owner or admin of this workspace adds its repos."}
            </EmptyState>
          ) : (
            <div className="px-4 py-3">
            <ol className="timeline">
              {unreleased > 0 && latest ? (
                <li className="flex gap-3 py-2.5">
                  <span aria-hidden className="timeline-node border-dashed text-muted-foreground">
                    <GitMerge className="size-3.5" />
                  </span>
                  <div className="flex min-w-0 flex-col">
                    <span className="font-medium">Unreleased</span>
                    <span className="text-sm text-muted-foreground">
                      {unreleased} merged PR{unreleased === 1 ? "" : "s"} since <span className="font-mono">{latest.name}</span>
                    </span>
                  </div>
                </li>
              ) : null}
              {versions.map((v, i) => {
                const older = versions[i + 1];
                return (
                  <li key={v.name} className="flex gap-3 py-2.5">
                    <span aria-hidden className={`timeline-node ${i === 0 ? "border-primary bg-primary text-primary-foreground" : "text-muted-foreground"}`}>
                      <Tag className="size-3" />
                    </span>
                    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-4 gap-y-1">
                      <div className="flex min-w-0 flex-col">
                        <span className="flex items-center gap-2">
                          <span className="font-mono font-medium">{v.name}</span>
                          {i === 0 ? <span className="chip chip-primary">Latest</span> : null}
                        </span>
                        <span className="text-sm text-muted-foreground">
                          <time dateTime={v.date}>{dateFmt.format(new Date(v.date))}</time>
                          {older ? (
                            <>
                              {" · "}
                              <span className="tabular-nums">{v.prs}</span> PR{v.prs === 1 ? "" : "s"}
                            </>
                          ) : null}
                        </span>
                      </div>
                      {older ? (
                        <span className="ml-auto flex items-center gap-4">
                          <Link
                            href={notesHref(v.name)}
                            className="inline-flex min-h-11 items-center gap-1.5 text-sm lg:min-h-0"
                            aria-label={`Release notes of ${v.name}`}
                          >
                            <FileText aria-hidden className="size-4" />
                            Notes
                          </Link>
                          <Link
                            href={compareHref(older.name, v.name)}
                            className="inline-flex min-h-11 items-center gap-1.5 text-sm lg:min-h-0"
                            aria-label={`Compare ${older.name} to ${v.name}`}
                          >
                            <GitCompareArrows aria-hidden className="size-4" />
                            vs {older.name}
                          </Link>
                        </span>
                      ) : (
                        <span className="ml-auto text-sm text-muted-foreground">First version</span>
                      )}
                    </div>
                  </li>
                );
              })}
            </ol>
            </div>
          )}
        </Card>

        <div className="flex flex-col gap-6">
          <SyncPanel slug={project.slug} run={project.last_sync} hasRepos={project.repos.length > 0}>
            {project.repos.length ? <LiveStatus project={project} /> : null}
          </SyncPanel>
          <Card as="section" aria-labelledby="repos">
            <div className="card-header">
              <h2 id="repos">Repos</h2>
              <span className="text-sm text-muted-foreground tabular-nums">{project.repos.length}</span>
            </div>
            {project.repos.length ? (
              <ul className="divide-y divide-border">
                {project.repos.map((r) => (
                  <li key={r.id} className="flex items-center gap-2 py-2 pr-2 pl-4">
                    <div className="flex min-w-0 flex-1 flex-col">
                      <a href={`https://github.com/${r.full_name}`} target="_blank" rel="noreferrer" className="truncate font-mono text-sm">
                        {r.full_name}
                      </a>
                      <span className="text-xs text-muted-foreground">
                        {r.default_branch ? <span className="font-mono">{r.default_branch}</span> : null}
                        {r.default_branch ? " · " : null}
                        {r.synced_at ? (
                          <>
                            synced <RelativeTime iso={r.synced_at} />
                          </>
                        ) : (
                          "not synced yet"
                        )}
                      </span>
                    </div>
                    {manage ? <RemoveRepoButton slug={project.slug} repoId={r.id} name={r.full_name} /> : null}
                  </li>
                ))}
              </ul>
            ) : null}
            {manage ? (
              <div className="border-t border-border p-4">
                <AddRepoForm slug={project.slug} />
              </div>
            ) : null}
          </Card>
        </div>
      </div>
    </>
  );
}

/** Whether GitHub webhooks keep the project current, when the last one came, and the last refresh error. */
function LiveStatus({ project }: { project: ProjectDetail["project"] }) {
  if (!project.live) {
    return (
      <p className="border-t border-border pt-3 text-xs text-muted-foreground">
        Live updates need the GitHub App on this workspace.{" "}
        <Link href="/workspace" className="underline underline-offset-2">
          Workspace settings
        </Link>
      </p>
    );
  }
  const lastEvent = project.repos.reduce<string | null>(
    (latest, r) => (r.event_at && (!latest || r.event_at > latest) ? r.event_at : latest),
    null,
  );
  const failed = project.repos.filter((r) => r.live_error);
  return (
    <div className="flex flex-col gap-2 border-t border-border pt-3">
      <p className="flex items-center gap-2 text-xs text-muted-foreground">
        <Radio aria-hidden className="size-4 shrink-0 text-success" />
        <span>
          Live: {lastEvent ? <>last GitHub event <RelativeTime iso={lastEvent} /></> : "waiting for the first GitHub event"}
        </span>
      </p>
      {failed.map((r) => (
        <p key={r.id} className="alert-error min-w-0 break-words">
          <span className="font-mono">{r.full_name}</span>: {r.live_error}
        </p>
      ))}
    </div>
  );
}
