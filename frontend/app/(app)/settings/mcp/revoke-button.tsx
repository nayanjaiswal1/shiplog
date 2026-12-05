"use client";

import { useTransition } from "react";
import { toast } from "sonner";
import type { ActionResult } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";

/** Confirms, then runs a bound revoke action (an MCP token or a connected app). */
export function RevokeButton({ name, confirm, revoke }: { name: string; confirm: string; revoke: () => Promise<ActionResult> }) {
  const [pending, start] = useTransition();
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={pending}
      onClick={() => {
        if (!window.confirm(confirm)) return;
        start(async () => {
          const res = await revoke();
          if (res.ok) toast.success(`Revoked ${name}`);
          else toast.error(res.error ?? "Could not revoke access.");
        });
      }}
    >
      {pending ? "Revoking…" : "Revoke"}
    </Button>
  );
}
