"use client";

import { CircleAlert } from "lucide-react";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";

export default function ErrorPage({ error, reset }: { error: Error & { digest?: string }; reset: () => void }) {
  const down = error.name === "BackendUnavailableError";
  return (
    <div role="alert" className="card-base mt-6">
      <EmptyState icon={<CircleAlert />} title={down ? "shiplog server unreachable" : "This page failed to load"} action={<Button onClick={reset}>Try again</Button>}>
        {down ? "The API is not responding. Check that the backend is running, then try again." : "Something went wrong on our side. Try again; if it keeps failing, check the backend log."}
        {error.digest ? <span className="mt-2 block font-mono text-xs">Ref {error.digest}</span> : null}
      </EmptyState>
    </div>
  );
}
