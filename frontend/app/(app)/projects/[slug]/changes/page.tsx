import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, CircleAlert, ExternalLink, GitMerge } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { Pagination } from "@/components/pagination";
import type { MergedChange, Page, ProjectDetail } from "@/lib/types";

type Props = { params: Promise<{ slug: string }>; searchParams: Promise<{ cursor?: string }> };

export const metadata: Metadata = { title: "What changed" };

const dateFmt = new Intl.DateTimeFormat("en", { day: "numeric", month: "short", year: "numeric" });

const KINDS: Record<string, { label: string; chip: string }> = {
  feat: { label: "New", chip: "chip-success" },
  fix: { label: "Fixed", chip: "chip-warning" },
};

export default async function ChangesPage({ params, searchParams }: Props) {
  const { slug } = await params;
  const { cursor } = await searchParams;
  const base = `/projects/${encodeURIComponent(slug)}/changes`;
  const [{ project }, page] = await Promise.all([
    apiGet<ProjectDetail>(`/api/projects/${encodeURIComponent(slug)}`),
    apiTry<Page<MergedChange>>(`/api${base}${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`),
  ]);
  const data = page.data;

  return (
    <>
      <Link href={`/projects/${project.slug}`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        {project.name}
      </Link>
      <PageHeader title="What changed" description="Every merged branch, newest first: what it changed and why, in plain words." />

      {page.ok ? null : (
        <p role="alert" className="alert-error">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          {page.error}
        </p>
      )}
      {data && data.items.length === 0 ? (
        <div className="card-base">
          <EmptyState icon={<GitMerge />} title="No merged pull requests yet">
            Merged pull requests appear here after the project syncs with GitHub.
          </EmptyState>
        </div>
      ) : null}
      {data?.items.length ? (
        <ol className="flex flex-col gap-4">
          {data.items.map((c) => (
            <Change key={`${c.repo}#${c.number}`} change={c} showRepo={project.repos.length > 1} />
          ))}
        </ol>
      ) : null}
      {data ? <Pagination basePath={base} cursor={cursor} next={data.next_cursor} /> : null}
    </>
  );
}

function Change({ change: c, showRepo }: { change: MergedChange; showRepo: boolean }) {
  const kind = KINDS[c.type] ?? { label: "Other", chip: "chip-muted" };
  return (
    <li className="card-base flex min-w-0 flex-col gap-3 p-4">
      <div className="flex flex-col gap-1">
        <p className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          <span className={`chip ${kind.chip}`}>{kind.label}</span>
          {c.breaking ? <span className="chip chip-danger">Breaking</span> : null}
          <time dateTime={c.merged_at}>{dateFmt.format(new Date(c.merged_at))}</time>
          <span>{c.release ? <span className="font-mono">{c.release}</span> : "Not in a release yet"}</span>
        </p>
        <h2 className="text-base leading-snug font-medium break-words first-letter:uppercase">{c.title.replace(/^[a-z]+(\([^)]*\))?!?:\s*/i, "")}</h2>
      </div>
      {c.summary ? (
        <div className="max-w-prose text-sm break-words whitespace-pre-line">{c.summary}</div>
      ) : (
        <p className="text-sm text-muted-foreground">
          No plain summary yet. Add an &ldquo;In plain words&rdquo; section to the pull request on GitHub and it shows here after the next sync.
        </p>
      )}
      {c.description ? (
        <details className="text-sm">
          <summary className="flex min-h-11 cursor-pointer items-center text-muted-foreground lg:min-h-0">Technical details</summary>
          <pre className="mt-2 text-[13px] break-words whitespace-pre-wrap">
            {c.description}
          </pre>
        </details>
      ) : null}
      <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
        <a href={c.url} target="_blank" rel="noreferrer" className="inline-flex min-h-11 items-center gap-1 font-mono lg:min-h-0">
          {showRepo ? c.repo : ""}#{c.number}
          <ExternalLink aria-hidden className="size-3" />
          <span className="sr-only">(opens GitHub)</span>
        </a>
        {c.author ? <span>by {c.author}</span> : null}
        <span className="tabular-nums">
          {c.files} file{c.files === 1 ? "" : "s"}, +{c.additions} −{c.deletions}
        </span>
      </p>
    </li>
  );
}
