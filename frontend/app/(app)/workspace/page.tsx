import type { Metadata } from "next";
import Link from "next/link";
import { CircleAlert, CircleCheck, Clock, UserPlus } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { GitHubMark } from "@/components/github-mark";
import { RelativeTime } from "@/components/relative-time";
import type { User, WorkspaceDetail } from "@/lib/types";
import { InviteForm } from "./invite-form";
import { MemberActions, RevokeInviteButton } from "./member-actions";

export const metadata: Metadata = { title: "Workspace" };

// Outcomes of the GitHub App Setup URL (app/github/setup/route.ts).
const NOTICES: Record<string, { ok: boolean; text: string }> = {
  linked: { ok: true, text: "GitHub App connected. Syncs in this workspace now read GitHub as the app." },
  requested: {
    ok: true,
    text: "Install requested. An owner of the organization approves it on GitHub; when they do, they land here and the workspace is set up.",
  },
  "403": { ok: false, text: "Only an admin of the GitHub account the app is installed on can connect it. Ask an organization owner to finish the install." },
  "409": { ok: false, text: "shiplog cannot see your organization memberships yet. Sign out, sign in again to grant access, then install again." },
  "404": { ok: false, text: "GitHub does not know that installation. Install the app again." },
  "503": { ok: false, text: "The GitHub App is not set up on this server." },
  error: { ok: false, text: "Could not connect the GitHub App. Try again." },
};

export default async function WorkspacePage({ searchParams }: { searchParams: Promise<{ github?: string }> }) {
  const { github } = await searchParams;
  const [detail, me] = await Promise.all([apiGet<WorkspaceDetail>("/api/workspace"), apiGet<User>("/api/me")]);
  const { workspace: ws, members, invites, can_manage: canManage, install_url: installUrl } = detail;
  const notice = github ? (NOTICES[github] ?? NOTICES.error) : null;
  const team = !ws.personal;

  return (
    <>
      <PageHeader
        title={ws.name}
        description={
          ws.personal
            ? "Your personal workspace. Only you see it."
            : "Members see the projects whose repos they can read on GitHub. Owners and admins manage projects and people."
        }
      />

      {notice ? (
        <div className={`card-base mb-6 flex items-start gap-3 p-4 text-sm ${notice.ok ? "border-success/40" : "border-destructive/40"}`}>
          {notice.ok ? <CircleCheck aria-hidden className="mt-0.5 size-4 shrink-0 text-success" /> : <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-destructive" />}
          <p>{notice.text}</p>
        </div>
      ) : null}

      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="flex min-w-0 flex-col gap-6">
          <section aria-labelledby="members" className="card-base overflow-hidden">
            <div className="card-header">
              <h2 id="members">Members</h2>
              <span className="text-sm text-muted-foreground tabular-nums">{members.length}</span>
            </div>
            <div className="table-cards">
              <table className="data-table">
                <thead>
                  <tr>
                    <th scope="col">Person</th>
                    <th scope="col">Role</th>
                    <th scope="col">Joined</th>
                    <th scope="col">
                      <span className="sr-only">Actions</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {members.map((m) => (
                    <tr key={m.user_id}>
                      <td>
                        <span className="flex min-w-0 items-center gap-2">
                          {/* eslint-disable-next-line nextjs/no-img-element -- 28px GitHub avatar; next/image adds nothing here */}
                          <img src={m.avatar_url} alt="" width={28} height={28} className="size-7 shrink-0 rounded-full bg-muted" />
                          <span className="flex min-w-0 flex-col">
                            <span className="truncate font-medium">
                              {m.name || m.login}
                              {m.user_id === me.id ? <span className="ml-1.5 text-xs text-muted-foreground">(you)</span> : null}
                            </span>
                            <span className="truncate text-xs text-muted-foreground">@{m.login}</span>
                          </span>
                        </span>
                      </td>
                      <td data-label="Role" className="capitalize">
                        {m.role}
                      </td>
                      <td data-label="Joined" className="text-muted-foreground">
                        <RelativeTime iso={m.joined_at} />
                      </td>
                      <td className="text-right">
                        {team ? <MemberActions member={m} self={m.user_id === me.id} viewerRole={ws.role} canManage={canManage} /> : null}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>

          {team && canManage ? (
            <section aria-labelledby="pending" className="card-base overflow-hidden">
              <div className="card-header">
                <h2 id="pending">Pending invitations</h2>
                <span className="text-sm text-muted-foreground tabular-nums">{invites.length}</span>
              </div>
              {invites.length === 0 ? (
                <EmptyState icon={<Clock />} title="No pending invitations">
                  Invite a teammate by GitHub username. They see the invitation in their workspace menu after signing in.
                </EmptyState>
              ) : (
                <ul className="divide-y divide-border">
                  {invites.map((inv) => (
                    <li key={inv.github_id} className="flex items-center gap-3 px-4 py-3">
                      <span className="flex min-w-0 flex-1 flex-col">
                        <span className="truncate font-medium">@{inv.login}</span>
                        <span className="text-xs text-muted-foreground">
                          As {inv.role}. Expires <RelativeTime iso={inv.expires_at} />.
                        </span>
                      </span>
                      <RevokeInviteButton githubId={inv.github_id} login={inv.login} />
                    </li>
                  ))}
                </ul>
              )}
            </section>
          ) : null}
        </div>

        <div className="flex flex-col gap-6">
          <section aria-labelledby="github" className="card-base h-fit">
            <div className="card-header">
              <h2 id="github" className="flex items-center gap-2">
                <GitHubMark className="size-4" />
                GitHub
              </h2>
              {ws.installed ? (
                <span className={ws.suspended ? "chip chip-warning" : "chip chip-success"}>{ws.suspended ? "Suspended" : "Connected"}</span>
              ) : (
                <span className="chip chip-muted">Not connected</span>
              )}
            </div>
            <div className="flex flex-col gap-3 p-4 text-sm">
              {ws.installed ? (
                <p className="text-muted-foreground">
                  The shiplog app is installed on <span className="font-medium text-foreground">@{ws.github_account}</span>.{" "}
                  {ws.suspended
                    ? "It is suspended on GitHub, so syncs use the GitHub access of whoever starts them until it is unsuspended."
                    : "Syncs read GitHub as the app; repos it is not installed on cannot be added."}
                </p>
              ) : (
                <p className="text-muted-foreground">Syncs use the GitHub access of whoever starts them.</p>
              )}
              {installUrl ? (
                <Button asChild variant="outline">
                  <a href={installUrl} className="hover:no-underline">
                    <GitHubMark className="size-4" />
                    Connect the GitHub App
                  </a>
                </Button>
              ) : null}
            </div>
          </section>

          {team && canManage ? (
            <InviteForm full={members.length + invites.length >= detail.max_members} />
          ) : ws.personal ? (
            <section aria-labelledby="team" className="card-base h-fit">
              <div className="card-header">
                <h2 id="team" className="flex items-center gap-2">
                  <UserPlus aria-hidden className="size-4" />
                  Work with a team
                </h2>
              </div>
              <div className="flex flex-col gap-3 p-4 text-sm">
                <p className="text-muted-foreground">Personal workspaces are just for you. Create a team workspace, or install the GitHub App on your organization, to invite people.</p>
                <Button asChild>
                  <Link href="/workspaces" className="hover:no-underline">
                    Set up a team
                  </Link>
                </Button>
              </div>
            </section>
          ) : null}
        </div>
      </div>
    </>
  );
}
