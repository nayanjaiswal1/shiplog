import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ArrowLeft, CircleAlert, FileCode2, GitPullRequest, KeyRound, Zap } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { DeleteButton } from "@/components/delete-button";
import { RelativeTime } from "@/components/relative-time";
import type { AgentKey, Page, PreviewCache, PrPreviews, ProjectDetail, ProjectSecret } from "@/lib/types";
import { formatMiB } from "../../../tasks/labels";
import { SLUG_PATTERN } from "@/lib/validation";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { usableKeys } from "../../../settings/coding-agents/rules";
import { deleteSecret, loadDraft } from "./actions";
import { DraftPanel } from "./draft-panel";
import { poolLines } from "./fast-start";
import { PrPreviewsSwitch } from "./pr-previews-switch";
import { SecretForm } from "./secret-form";

export const metadata: Metadata = { title: "Preview settings" };

export default async function SecretsPage({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  if (!SLUG_PATTERN.test(slug)) notFound();
  // At most MaxSecrets (100) per project, so the API answers in one page.
  // Keys: the first page, as on Tasks; the draft panel lists the usable ones.
  const [{ project }, list, ws, previews, cache, keys] = await Promise.all([
    apiGet<ProjectDetail>(`/api/projects/${slug}`),
    apiTry<Page<ProjectSecret>>(`/api/projects/${slug}/secrets`),
    activeWorkspace(),
    apiTry<PrPreviews>(`/api/projects/${slug}/pr-previews`),
    apiTry<PreviewCache>(`/api/projects/${slug}/preview-cache`),
    apiTry<Page<AgentKey>>("/api/agent-keys"),
  ]);
  const repos = project.repos.map((r) => r.full_name);
  const draft = repos[0] ? await loadDraft(project.slug, repos[0]) : undefined;
  const manage = canManage(ws);
  const secrets = list.data?.items ?? [];

  return (
    <>
      <Link href={`/projects/${project.slug}`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        {project.name}
      </Link>
      <PageHeader title="Preview settings" description="PR previews, what makes them start fast, and the secrets that previews of this project read from their environment, such as tokens for private packages.">
        {manage && list.ok ? <SecretForm slug={project.slug} /> : null}
      </PageHeader>

      <section aria-labelledby="pr-previews" className="card-base mb-6">
        <div className="card-header">
          <h2 id="pr-previews" className="flex items-center gap-2">
            <GitPullRequest aria-hidden className="size-4" />
            PR previews
          </h2>
          {previews.ok && previews.data && !previews.data.can_edit ? (
            <span className={`chip ${previews.data.enabled ? "chip-success" : "chip-muted"}`}>
              <span aria-hidden className="size-1.5 rounded-pill bg-current" />
              {previews.data.enabled ? "On" : "Off"}
            </span>
          ) : null}
        </div>
        <div className="flex flex-col gap-3 p-4 text-sm sm:flex-row sm:items-center sm:justify-between">
          <div className="flex min-w-0 flex-col gap-1">
            <p>Each PR opened on this project&rsquo;s repos gets its own preview. Label a PR &ldquo;no preview&rdquo; to skip it.</p>
            {previews.ok && previews.data && !previews.data.can_edit ? (
              <p className="text-muted-foreground">Owners and admins of this workspace turn PR previews on or off.</p>
            ) : null}
          </div>
          {!previews.ok || !previews.data ? (
            <p role="alert" className="alert-error break-words">
              <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
              {previews.error ?? "Could not load the PR preview setting."}
            </p>
          ) : previews.data.can_edit ? (
            <PrPreviewsSwitch slug={project.slug} enabled={previews.data.enabled} />
          ) : null}
        </div>
      </section>

      <section aria-labelledby="draft-config" className="card-base mb-6 min-w-0">
        <div className="card-header">
          <h2 id="draft-config" className="flex items-center gap-2">
            <FileCode2 aria-hidden className="size-4" />
            Preview config
          </h2>
        </div>
        <p className="px-4 pt-4 text-sm text-muted-foreground">
          A preview runs what <code>.shiplog/preview.yml</code> in the repo says. No file yet? Let a coding agent draft one from the repo, check it, then commit it.
        </p>
        <DraftPanel
          slug={project.slug}
          repos={repos}
          keys={keys.ok ? usableKeys(keys.data?.items ?? [], project.slug) : undefined}
          keysError={keys.ok ? undefined : (keys.error ?? "Could not load your keys.")}
          initial={{ repo: repos[0] ?? "", draft: draft?.ok ? (draft.data ?? null) : null, error: draft && !draft.ok ? (draft.error ?? "Could not load the stored draft.") : undefined }}
        />
      </section>

      <FastStart cache={cache.ok ? cache.data : undefined} error={cache.ok ? undefined : (cache.error ?? "Could not load what the runners keep.")} branches={[...new Set(project.repos.map((r) => r.default_branch))]} />

      {!list.ok ? (
        <p role="alert" className="alert-error">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          {list.error ?? "Could not load the secrets."}
        </p>
      ) : (
        <section aria-labelledby="secrets" className="card-base">
          <div className="card-header">
            <h2 id="secrets">Project secrets</h2>
            <span className="text-sm text-muted-foreground tabular-nums">{secrets.length}</span>
          </div>
          {secrets.length === 0 ? (
            <EmptyState icon={<KeyRound />} title="No secrets yet">
              <p>
                A preview reads a secret where <code>.shiplog/preview.yml</code> names it, as <code>{"${secrets.NAME}"}</code> in a service&apos;s env
                or under <code>prepare.secrets</code>. Values are stored encrypted and never shown again.
              </p>
              {manage ? null : <p className="mt-2">Owners and admins of this workspace add secrets.</p>}
            </EmptyState>
          ) : (
            <ul className="divide-y divide-border">
              {secrets.map((s) => (
                <li key={s.name} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                  <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="font-mono text-sm font-medium break-all">{s.name}</span>
                    <span className="text-xs text-muted-foreground">
                      updated <RelativeTime iso={s.updated_at} />
                      {s.updated_by ? ` by @${s.updated_by.login}` : null}
                    </span>
                  </div>
                  {manage ? (
                    <div className="flex gap-2">
                      <SecretForm slug={project.slug} name={s.name} />
                      <DeleteButton
                        label="Delete"
                        confirm={`Delete ${s.name}? Previews that use it fail until it is added again.`}
                        done={`${s.name} deleted`}
                        run={deleteSecret.bind(null, project.slug, s.name)}
                      />
                    </div>
                  ) : null}
                </li>
              ))}
            </ul>
          )}
          {manage || secrets.length === 0 ? null : (
            <p className="border-t border-border px-4 py-3 text-sm text-muted-foreground">Owners and admins of this workspace manage secrets.</p>
          )}
        </section>
      )}
    </>
  );
}

/** What the runners keep to start this project's tasks fast: project images and waiting workspaces (contracts m6 §9). */
function FastStart({ cache, error, branches }: { cache?: PreviewCache; error?: string; branches: string[] }) {
  const images = cache?.images ?? [];
  const pool = poolLines(cache?.pool ?? []);
  const base = branches.length ? branches.join(" or ") : "the base branch";
  return (
    <section aria-labelledby="fast-start" className="card-base mb-6 overflow-hidden">
      <div className="card-header">
        <h2 id="fast-start" className="flex items-center gap-2">
          <Zap aria-hidden className="size-4" />
          Fast start
        </h2>
      </div>
      {error ? (
        <p role="alert" className="alert-error m-4 break-words">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          {error}
        </p>
      ) : (
        <div className="grid gap-6 p-4 text-sm md:grid-cols-2">
          <div className="flex min-w-0 flex-col gap-2">
            <h3 className="font-medium">Project image</h3>
            {images.length === 0 ? (
              <p className="text-muted-foreground">No project image yet. The first task on {base} builds it.</p>
            ) : (
              <ul className="flex flex-col gap-2">
                {images.map((i) => (
                  <li key={`${i.runner.id}/${i.key}`} className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                    <span className="truncate font-medium">{i.runner.name}</span>
                    <span className="text-muted-foreground tabular-nums">
                      Built <RelativeTime iso={i.built_at} /> · {formatMiB(i.size_mib)}
                    </span>
                    {i.rebuilding ? (
                      <span className="chip chip-primary">
                        <span aria-hidden className="size-1.5 rounded-pill bg-current motion-safe:animate-pulse" />
                        Rebuilding
                      </span>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}
          </div>
          <div className="flex min-w-0 flex-col gap-2">
            <h3 className="font-medium">Waiting workspaces</h3>
            {pool.length === 0 ? (
              <p className="text-muted-foreground">None yet. A runner keeps one ready for {base} after it runs a task with an agent here.</p>
            ) : (
              <ul className="flex flex-col gap-2">
                {pool.map(({ runner, lines }) => (
                  <li key={runner.id} className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-1">
                    <span className="truncate font-medium">{runner.name}</span>
                    <span className="font-mono text-xs text-muted-foreground tabular-nums">{lines.join(", ")}</span>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      )}
    </section>
  );
}
