"use client";

import { UserMinus } from "lucide-react";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import type { Member, WorkspaceRole } from "@/lib/types";
import { removeMember, revokeInvite, setMemberRole } from "../actions";

const ROLES: WorkspaceRole[] = ["member", "admin", "owner"];

/** Role picker and remove button for managers; a leave button on your own row. */
export function MemberActions({ member, self, viewerRole, canManage }: { member: Member; self: boolean; viewerRole: WorkspaceRole; canManage: boolean }) {
  const [pending, start] = useTransition();
  const name = member.name || member.login;
  // Only owners touch an owner, or grant ownership.
  const manageable = canManage && !self && (member.role !== "owner" || viewerRole === "owner");
  const roles = viewerRole === "owner" ? ROLES : ROLES.filter((r) => r !== "owner");

  if (self) {
    return (
      <Button
        variant="outline"
        size="sm"
        disabled={pending}
        onClick={() => {
          if (!window.confirm("Leave this workspace? You lose access to its projects until someone invites you again.")) return;
          start(async () => {
            const res = await removeMember(member.user_id, true);
            if (res && !res.ok) toast.error(res.error ?? "Could not leave the workspace.");
          });
        }}
      >
        {pending ? "Leaving…" : "Leave"}
      </Button>
    );
  }
  if (!manageable) return null;

  return (
    <span className="inline-flex items-center gap-2">
      <label className="sr-only" htmlFor={`role-${member.user_id}`}>
        Role of {name}
      </label>
      <select
        id={`role-${member.user_id}`}
        value={member.role}
        disabled={pending}
        onChange={(e) => {
          const role = e.target.value as WorkspaceRole;
          start(async () => {
            const res = await setMemberRole(member.user_id, role);
            if (res.ok) toast.success(`${name} is now ${role === "admin" ? "an admin" : `a ${role}`}`);
            else toast.error(res.error ?? "Could not change the role.");
          });
        }}
        className="h-11 rounded-md border border-input bg-background px-2 text-sm text-foreground capitalize lg:h-9"
      >
        {roles.map((r) => (
          <option key={r} value={r}>
            {r}
          </option>
        ))}
      </select>
      <Button
        variant="ghost"
        size="icon"
        aria-label={`Remove ${name}`}
        title={`Remove ${name}`}
        disabled={pending}
        onClick={() => {
          if (!window.confirm(`Remove ${name} from this workspace? Their MCP tokens for it stop working.`)) return;
          start(async () => {
            const res = await removeMember(member.user_id, false);
            if (res.ok) toast.success(`Removed ${name}`);
            else toast.error(res.error ?? "Could not remove the member.");
          });
        }}
      >
        <UserMinus aria-hidden />
      </Button>
    </span>
  );
}

export function RevokeInviteButton({ githubId, login }: { githubId: number; login: string }) {
  const [pending, start] = useTransition();
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={pending}
      onClick={() => {
        if (!window.confirm(`Cancel the invitation for @${login}?`)) return;
        start(async () => {
          const res = await revokeInvite(githubId);
          if (res.ok) toast.success(`Invitation for @${login} cancelled`);
          else toast.error(res.error ?? "Could not cancel the invitation.");
        });
      }}
    >
      {pending ? "Cancelling…" : "Cancel"}
    </Button>
  );
}
