"use client";

import { useRouter } from "next/navigation";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { acceptInvite, declineInvite, switchWorkspace } from "../actions";

export function SwitchButton({ id, name }: { id: string; name: string }) {
  const router = useRouter();
  const [pending, start] = useTransition();
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await switchWorkspace(id);
          if (!res.ok) {
            toast.error(res.error ?? "Could not switch workspace.");
            return;
          }
          toast.success(`Switched to ${name}`);
          router.push("/projects");
        })
      }
    >
      {pending ? "Switching…" : "Switch"}
    </Button>
  );
}

export function InviteResponse({ id, name }: { id: string; name: string }) {
  const router = useRouter();
  const [pending, start] = useTransition();
  return (
    <span className="flex gap-2">
      <Button
        size="sm"
        disabled={pending}
        onClick={() =>
          start(async () => {
            const res = await acceptInvite(id);
            if (!res.ok) {
              toast.error(res.error ?? "Could not join the workspace.");
              return;
            }
            toast.success(`You joined ${name}`);
            router.push("/projects");
          })
        }
      >
        {pending ? "Joining…" : "Join"}
      </Button>
      <Button
        size="sm"
        variant="outline"
        disabled={pending}
        onClick={() => {
          if (!window.confirm(`Decline the invitation to ${name}? Someone there has to invite you again.`)) return;
          start(async () => {
            const res = await declineInvite(id);
            if (res.ok) toast.success("Invitation declined");
            else toast.error(res.error ?? "Could not decline the invitation.");
          });
        }}
      >
        Decline
      </Button>
    </span>
  );
}
