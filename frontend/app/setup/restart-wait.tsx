"use client";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { CircleAlert, Loader2, RotateCw } from "lucide-react";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { DONE_POLL_MS, DONE_WAIT_MS } from "./setup";

/**
 * /setup?done=1 while the API restarts into ready mode (contracts m7 §3.1): re-renders the page, which reads
 * GET /api/setup on the server, every 2 s; gives up after 2 minutes with a retry. `ready` comes from that read.
 */
export function RestartWait({ ready }: { ready: boolean }) {
  const router = useRouter();
  const [round, setRound] = useState(0);
  const [timedOut, setTimedOut] = useState(false);

  useEffect(() => {
    if (ready) return;
    const tick = setInterval(() => router.refresh(), DONE_POLL_MS);
    const stop = setTimeout(() => {
      clearInterval(tick);
      setTimedOut(true);
    }, DONE_WAIT_MS);
    return () => {
      clearInterval(tick);
      clearTimeout(stop);
    };
  }, [ready, round, router]);

  if (ready) return null;
  if (timedOut) {
    return (
      <div className="flex flex-col gap-3">
        <p role="alert" className="alert-error">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          shiplog has not come back after 2 minutes. Check the backend&rsquo;s logs (docker compose logs backend in deploy/local), then check again.
        </p>
        <Button
          variant="outline"
          onClick={() => {
            setTimedOut(false);
            setRound((r) => r + 1);
            router.refresh();
          }}
        >
          <RotateCw aria-hidden />
          Check again
        </Button>
      </div>
    );
  }
  return (
    <output className="flex items-center gap-3 rounded-md border border-border bg-muted px-3 py-3 text-sm">
      <Loader2 aria-hidden className="size-4 shrink-0 text-primary motion-safe:animate-spin" />
      Restarting shiplog with your new GitHub App. This takes a few seconds.
    </output>
  );
}
