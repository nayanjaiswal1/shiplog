"use client";

import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@/shared/ui/button";
import { revokeMcpToken } from "../../actions";

export function RevokeTokenButton({ id, name }: { id: string; name: string }) {
  const [pending, start] = useTransition();
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={pending}
      onClick={() => {
        if (!window.confirm(`Revoke "${name}"? Clients using it stop working at once. This cannot be undone.`)) return;
        start(async () => {
          const res = await revokeMcpToken(id);
          if (res.ok) toast.success(`Revoked ${name}`);
          else toast.error(res.error ?? "Could not revoke the token.");
        });
      }}
    >
      {pending ? "Revoking…" : "Revoke"}
    </Button>
  );
}
