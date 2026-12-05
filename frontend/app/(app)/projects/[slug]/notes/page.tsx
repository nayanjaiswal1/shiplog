import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, CircleAlert, ExternalLink, FileText, Sparkles, Tags } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import { SelectField } from "@/components/select-field";
import type { ProjectDetail, ReleaseNote, ReleaseNotesPage } from "@/lib/types";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { GenerateButton, NoteActions } from "./note-actions";
import { NotesSettingsForm } from "./settings-form";

type Props = {
  params: Promise<{ slug: string }>;
  searchParams: Promise<{ tag?: string; repo?: string; note?: string; cursor?: string }>;
};

export const metadata: Metadata = { title: "Release notes" };

export default async function ReleaseNotesPage({ params, searchParams }: Props) {
  const { slug } = await params;
  const sp = await searchParams;
  const [{ project, versions }, ws] = await Promise.all([apiGet<ProjectDetail>(`/api/projects/${encodeURIComponent(slug)}`), activeWorkspace()]);
  const manage = canManage(ws);
  const tag = sp.tag ?? versions[0]?.name ?? "";
  const repo = project.repos.find((r) => r.id === sp.repo) ?? project.repos[0];
  const query = new URLSearchParams(repo ? { tag, repo: repo.id } : { tag });
  const base = `/projects/${project.slug}/notes?${query}`;
  if (sp.cursor) query.set("cursor", sp.cursor);
  const page = versions.length && repo ? await apiTry<ReleaseNotesPage>(`/api/projects/${encodeURIComponent(slug)}/release-notes?${query}`) : null;
  const data = page?.data;
  const selected = data?.items.find((n) => String(n.id) === sp.note) ?? data?.items[0];
  const noteHref = (id: number) => `${base}${sp.cursor ? `&cursor=${encodeURIComponent(sp.cursor)}` : ""}&note=${id}`;

  return (
    <>
      <Link href={`/projects/${project.slug}`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        {project.name}
      </Link>
      <PageHeader title="Release notes" description="Engineering notes for a version tag, from the PRs since the previous one. Same facts, same notes." />

      {!repo || versions.length === 0 ? (
        <div className="card-base">
          <EmptyState
            icon={<Tags />}
            title="No version tags yet"
            action={
              <Button asChild>
                <Link href={`/projects/${project.slug}`} className="hover:no-underline">
                  Go to the project
                </Link>
              </Button>
            }
          >
            Release notes need semver tags such as v1.2.0. Tag a release, then sync the project.
          </EmptyState>
        </div>
      ) : (
        <div className="flex flex-col gap-6">
          {/* A plain GET form: works without JavaScript and keeps the choice in the URL. */}
          <form method="get" aria-label="Choose a version" className="card-base flex flex-wrap items-end gap-3 p-4">
            <SelectField name="tag" label="Version" value={tag} options={versions.map((v) => ({ value: v.name, label: v.name }))} />
            {project.repos.length > 1 ? (
              <SelectField name="repo" label="Repo" value={repo.id} options={project.repos.map((r) => ({ value: r.id, label: r.full_name }))} />
            ) : null}
            <Button type="submit" variant="outline" className="w-full sm:w-auto">
              Show notes
            </Button>
          </form>

          {page && !page.ok ? (
            <p role="alert" className="alert-error">
              <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
              {page.error}
            </p>
          ) : null}

          {data ? (
            <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
              {selected ? (
                <NoteView note={selected} slug={project.slug} manage={manage} aiReady={data.ai_ready} latest={selected.id === data.items[0]?.id && !sp.cursor} />
              ) : (
                <div className="card-base h-fit">
                  <EmptyState icon={<FileText />} title={`No notes for ${tag} yet`} action={<GenerateButton slug={project.slug} repoId={repo.id} tag={tag} label="Generate notes" />}>
                    shiplog writes them when a new tag is synced. Generate them now from the PRs between {tag} and the version before it.
                  </EmptyState>
                </div>
              )}
              <div className="flex flex-col gap-6">
                <section aria-labelledby="history" className="card-base h-fit">
                  <div className="card-header">
                    <h2 id="history">History</h2>
                    <span className="text-sm text-muted-foreground tabular-nums">{data.items.length}{data.next_cursor ? "+" : ""}</span>
                  </div>
                  {data.items.length ? (
                    <ol className="divide-y divide-border">
                      {data.items.map((n) => (
                        <li key={n.id}>
                          <Link
                            href={noteHref(n.id)}
                            aria-current={n.id === selected?.id ? "true" : undefined}
                            className="flex min-h-11 flex-col gap-0.5 px-4 py-2.5 text-sm hover:bg-muted hover:no-underline aria-[current=true]:bg-muted"
                          >
                            <span className="flex items-center gap-2 text-foreground">
                              {n.source === "ai" ? <Sparkles aria-hidden className="size-3.5 text-primary" /> : <FileText aria-hidden className="size-3.5 text-muted-foreground" />}
                              {n.source === "ai" ? "AI polished" : "Generated"}
                              {n.published_at ? <span className="chip chip-success">Published</span> : null}
                            </span>
                            <span className="text-xs text-muted-foreground">
                              <RelativeTime iso={n.created_at} />
                              {n.created_by ? ` by ${n.created_by}` : " on tag"}
                            </span>
                          </Link>
                        </li>
                      ))}
                    </ol>
                  ) : (
                    <p className="px-4 py-3 text-sm text-muted-foreground">Every version you generate or polish is kept here.</p>
                  )}
                  <div className="px-4 pb-3">
                    <Pagination basePath={base} cursor={sp.cursor} next={data.next_cursor} />
                  </div>
                </section>
                <NotesSettingsForm slug={project.slug} settings={data.settings} manage={manage} />
              </div>
            </div>
          ) : null}
        </div>
      )}
    </>
  );
}

const timeFmt = new Intl.DateTimeFormat("en", { dateStyle: "medium", timeStyle: "short" });

function NoteView({ note, slug, manage, aiReady, latest }: { note: ReleaseNote; slug: string; manage: boolean; aiReady: boolean; latest: boolean }) {
  return (
    <section aria-labelledby="notes" className="card-base h-fit min-w-0">
      <div className="card-header">
        <div className="flex min-w-0 flex-col gap-1">
          <h2 id="notes" className="flex flex-wrap items-baseline gap-x-2 font-mono">
            {note.tag}
            <span className="font-sans text-sm font-normal text-muted-foreground">
              since <span className="font-mono">{note.prev_tag}</span>
            </span>
          </h2>
          <p className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
            {note.source === "ai" ? (
              <span className="chip chip-primary" title={note.model}>
                <Sparkles aria-hidden className="size-3" />
                AI polished
              </span>
            ) : (
              <span className="chip chip-muted">Generated</span>
            )}
            {latest ? null : <span className="chip chip-warning">Older version</span>}
            <time dateTime={note.created_at}>{timeFmt.format(new Date(note.created_at))}</time>
          </p>
        </div>
        {note.published_at && note.release_url ? (
          <a href={note.release_url} target="_blank" rel="noreferrer" className="inline-flex min-h-11 items-center gap-1.5 text-sm lg:min-h-0">
            <span className="chip chip-success">Published</span>
            <span>
              <RelativeTime iso={note.published_at} />
            </span>
            <ExternalLink aria-hidden className="size-3.5" />
            <span className="sr-only">(opens the GitHub Release)</span>
          </a>
        ) : (
          <span className="chip chip-muted">Not published</span>
        )}
      </div>
      {note.publish_error ? (
        <p role="alert" className="alert-error mx-4 mt-4">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          {note.publish_error}
        </p>
      ) : null}
      <pre className="m-4 text-[13px] break-words whitespace-pre-wrap">{note.body}</pre>
      <div className="border-t border-border p-4">
        <NoteActions slug={slug} note={note} manage={manage} aiReady={aiReady} />
      </div>
    </section>
  );
}
