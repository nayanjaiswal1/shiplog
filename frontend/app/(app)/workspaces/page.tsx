import type { Metadata } from "next";
import { Building2, Mail } from "lucide-react";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { GitHubMark } from "@/components/github-mark";
import { RelativeTime } from "@/components/relative-time";
import { getWorkspaces } from "@/lib/workspace";
import { CreateWorkspaceForm } from "./create-workspace-form";
import { InviteResponse, SwitchButton } from "./workspace-actions";

export const metadata: Metadata = { title: "Workspaces" };

export default async function WorkspacesPage() {
  const { items, invites, install_url } = await getWorkspaces();

  return (
    <>
      <PageHeader
        title="Workspaces"
        description="A workspace is a team: its projects, its members and its GitHub connection. Switch from the menu at the top of the sidebar."
      />

      {invites.length > 0 ? (
        <section aria-labelledby="invites" className="card-base mb-6 overflow-hidden border-primary/40">
          <div className="card-header">
            <h2 id="invites" className="flex items-center gap-2">
              <Mail aria-hidden className="size-4 text-primary" />
              Invitations
            </h2>
          </div>
          <ul className="divide-y divide-border">
            {invites.map((inv) => (
              <li key={inv.workspace_id} className="flex flex-col gap-3 px-4 py-3 sm:flex-row sm:items-center">
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate font-semibold">{inv.workspace_name}</span>
                  <span className="text-sm text-muted-foreground">
                    @{inv.invited_by} invited you as {inv.role === "admin" ? "an admin" : "a member"}. Expires <RelativeTime iso={inv.expires_at} />.
                  </span>
                </span>
                <InviteResponse id={inv.workspace_id} name={inv.workspace_name} />
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <section aria-labelledby="mine" className="card-base h-fit overflow-hidden">
          <div className="card-header">
            <h2 id="mine">Your workspaces</h2>
            <span className="text-sm text-muted-foreground tabular-nums">{items.length}</span>
          </div>
          <div className="table-cards">
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">Workspace</th>
                  <th scope="col">Your role</th>
                  <th scope="col">GitHub</th>
                  <th scope="col">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {items.map((ws) => (
                  <tr key={ws.id}>
                    <td>
                      <span className="flex min-w-0 flex-col">
                        <span className="truncate font-semibold">{ws.name}</span>
                        <span className="text-xs text-muted-foreground">{ws.personal ? "Personal, only you" : "Team"}</span>
                      </span>
                    </td>
                    <td data-label="Your role" className="capitalize">
                      {ws.role}
                    </td>
                    <td data-label="GitHub">
                      {ws.installed ? (
                        <span className={ws.suspended ? "chip chip-warning" : "chip chip-success"}>
                          @{ws.github_account}
                          {ws.suspended ? " · suspended" : ""}
                        </span>
                      ) : (
                        <span className="text-sm text-muted-foreground">Members&apos; own access</span>
                      )}
                    </td>
                    <td className="text-right">{ws.active ? <span className="chip chip-primary">Current</span> : <SwitchButton id={ws.id} name={ws.name} />}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>

        <div className="flex flex-col gap-6">
          {install_url ? (
            <section aria-labelledby="connect-org" className="card-base">
              <div className="card-header">
                <h2 id="connect-org" className="flex items-center gap-2">
                  <Building2 aria-hidden className="size-4" />
                  Bring your team
                </h2>
              </div>
              <div className="flex flex-col gap-3 p-4 text-sm">
                <p className="text-muted-foreground">
                  Install the shiplog GitHub App on your organization. The installation becomes a workspace, syncs read GitHub as the app, and each member sees only
                  the repos they can read on GitHub.
                </p>
                <Button asChild>
                  <a href={install_url} className="hover:no-underline">
                    <GitHubMark className="size-4" />
                    Install on GitHub
                  </a>
                </Button>
              </div>
            </section>
          ) : null}
          <CreateWorkspaceForm />
        </div>
      </div>
    </>
  );
}
