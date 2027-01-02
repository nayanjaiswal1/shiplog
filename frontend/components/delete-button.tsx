"use client";

import { Trash2 } from "lucide-react";
import { useTransition } from "react";
import { toast } from "sonner";
import type { ActionResult } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";

/** A destructive button that asks first, then runs a bound server action and reports the result in a toast. */
export function DeleteButton({
  label,
  confirm,
  done,
  run,
}: {
  /** Visible text and accessible name, e.g. "Delete runner". */
  label: string;
  confirm: string;
  done: string;
  run: () => Promise<ActionResult>;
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
          const res = await run();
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
