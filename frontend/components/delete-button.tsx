"use client";

import { Trash2 } from "lucide-react";
import { useTransition } from "react";
import { toast } from "sonner";
import type { ActionResult } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";

/**
 * A destructive button that asks first, then runs a bound server action and reports the result in a toast.
 * orElse: when the action answers 409 with orElse.code, ask orElse.confirm (after the API's sentence) and run orElse.run.
 */
export function DeleteButton({
  label,
  confirm,
  done,
  run,
  orElse,
}: {
  /** Visible text and accessible name, e.g. "Delete runner". */
  label: string;
  confirm: string;
  done: string;
  run: () => Promise<ActionResult & { code?: string }>;
  orElse?: { code: string; confirm: string; run: () => Promise<ActionResult> };
}) {
  const [pending, start] = useTransition();
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={pending}
      onClick={() => {
        if (!window.confirm(confirm)) return;
        start(async () => {
          let res: ActionResult & { code?: string } = await run();
          if (!res.ok && orElse && res.status === 409 && res.code === orElse.code) {
            if (!window.confirm(`${orElse.confirm}\n\n${res.error ?? ""}`.trim())) return;
            res = await orElse.run();
          }
          if (res.ok) toast.success(done);
          else toast.error(res.error ?? "Could not delete it. Try again.");
        });
      }}
    >
      <Trash2 aria-hidden />
      {pending ? "Deleting…" : label}
    </Button>
  );
}
