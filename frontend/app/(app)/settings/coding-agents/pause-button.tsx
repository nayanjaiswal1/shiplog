"use client";

import { Pause, Play } from "lucide-react";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { setKeyPaused } from "./actions";

/** Pause cuts running turns off at once; Resume lets tasks use the key again. */
export function PauseButton({ id, name, paused }: { id: string; name: string; paused: boolean }) {
  const [pending, start] = useTransition();
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await setKeyPaused(id, !paused);
          if (res.ok) toast.success(paused ? `Resumed ${name}` : `Paused ${name}. Tasks using it stop and ask for another key.`);
          else toast.error(res.error ?? (paused ? "Could not resume the key." : "Could not pause the key."));
        })
      }
    >
      {paused ? <Play aria-hidden /> : <Pause aria-hidden />}
      {pending ? (paused ? "Resuming…" : "Pausing…") : paused ? "Resume" : "Pause"}
    </Button>
  );
}
