import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ArrowLeft, CircleAlert, KeyRound } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { DeleteButton } from "@/components/delete-button";
import { RelativeTime } from "@/components/relative-time";
import type { Page, ProjectDetail, ProjectSecret } from "@/lib/types";
import { SLUG_PATTERN } from "@/lib/validation";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { deleteSecret } from "./actions";
import { SecretForm } from "./secret-form";

export const metadata: Metadata = { title: "Secrets" };

export default async function SecretsPage({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  if (!SLUG_PATTERN.test(slug)) notFound();
  // At most MaxSecrets (100) per project, so the API answers in one page.
  const [{ project }, list, ws] = await Promise.all([
    apiGet<ProjectDetail>(`/api/projects/${slug}`),
    apiTry<Page<ProjectSecret>>(`/api/projects/${slug}/secrets`),
    activeWorkspace(),
  ]);
  const manage = canManage(ws);
  const secrets = list.data?.items ?? [];

  return (
    <>
      <Link href={`/projects/${project.slug}`} className="mb-3 inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground lg:min-h-0">
        <ArrowLeft aria-hidden className="size-4" />
        {project.name}
      </Link>
      <PageHeader title="Secrets" description="Values that previews of this project read from their environment, such as tokens for private packages.">
        {manage && list.ok ? <SecretForm slug={project.slug} /> : null}
      </PageHeader>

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
