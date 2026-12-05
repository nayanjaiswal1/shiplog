import type { Metadata } from "next";
import Link from "next/link";
import { FileCode2, FolderGit2, Plus } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import type { Page, ProjectSummary } from "@/lib/types";
import { activeWorkspace, canManage } from "@/lib/workspace";

export const metadata: Metadata = { title: "Projects" };

export default async function ProjectsPage({ searchParams }: { searchParams: Promise<{ cursor?: string }> }) {
  const { cursor } = await searchParams;
  const [page, ws] = await Promise.all([
    apiGet<Page<ProjectSummary>>(`/api/projects${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`),
    activeWorkspace(),
  ]);
  const empty = page.items.length === 0 && !cursor;
  const manage = canManage(ws);

  return (
    <>
      <PageHeader title="Projects" description="A project groups the repos that ship together under one version line.">
        {empty || !manage ? null : (
          <div className="flex gap-2">
            <Button asChild variant="outline">
              <Link href="/projects/new?mode=import" className="hover:no-underline">
                <FileCode2 aria-hidden />
                Import
              </Link>
            </Button>
            <Button asChild>
              <Link href="/projects/new" className="hover:no-underline">
                <Plus aria-hidden />
                New project
              </Link>
            </Button>
          </div>
        )}
      </PageHeader>

      {empty && !manage ? (
        <div className="card-base">
          <EmptyState icon={<FolderGit2 />} title="No projects you can see yet">
            Members see a project once they can read every repo in it on GitHub. Ask an owner or admin of {ws.name} to add one.
          </EmptyState>
        </div>
      ) : empty ? (
        <div className="card-base">
          <EmptyState
            icon={<FolderGit2 />}
            title="Create your first project"
            action={
              <>
                <Button asChild>
                  <Link href="/projects/new" className="hover:no-underline">
                    <Plus aria-hidden />
                    New project
                  </Link>
                </Button>
                <Button asChild variant="outline">
                  <Link href="/projects/new?mode=import" className="hover:no-underline">
                    Import shiplog.yml
                  </Link>
                </Button>
              </>
            }
          >
            Add the repos that release together. shiplog syncs their PRs, tags, issues and CI runs, then you compare any two versions.
          </EmptyState>
        </div>
      ) : (
        <div className="card-base table-cards overflow-hidden">
          <table className="data-table">
            <thead>
              <tr>
                <th scope="col">Project</th>
                <th scope="col">Repos</th>
                <th scope="col" className="w-44">
                  Last sync
                </th>
              </tr>
            </thead>
            <tbody>
              {page.items.map((p) => (
                <tr key={p.slug} className="row-link relative">
                  <td>
                    <Link href={`/projects/${p.slug}`} className="flex min-w-0 flex-col text-foreground after:absolute after:inset-0 hover:no-underline">
                      <span className="font-semibold">{p.name}</span>
                      <span className="font-mono text-xs text-muted-foreground">{p.slug}</span>
                    </Link>
                  </td>
                  <td data-label="Repos">
                    {p.repos.length ? (
                      <span className="flex flex-wrap justify-end gap-1 sm:justify-start">
                        {p.repos.slice(0, 3).map((r) => (
                          <span key={r} className="tag-chip">
                            {r}
                          </span>
                        ))}
                        {p.repos.length > 3 ? <span className="text-xs text-muted-foreground">+{p.repos.length - 3} more</span> : null}
                      </span>
                    ) : (
                      <span className="text-muted-foreground">None yet</span>
                    )}
                  </td>
                  <td data-label="Last sync" className="text-muted-foreground">
                    {p.synced_at ? <RelativeTime iso={p.synced_at} /> : <span className="chip chip-muted">Not synced</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {page.items.length === 0 ? <p className="px-4 py-6 text-sm text-muted-foreground">No more projects.</p> : null}
        </div>
      )}
      <Pagination basePath="/projects" cursor={cursor} next={page.next_cursor} />
    </>
  );
}
