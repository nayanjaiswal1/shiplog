"use client";

import { Check, ExternalLink } from "lucide-react";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { approveCommit, approveConfig, openTask } from "../actions";

/**
 * Asks the API for a one-time link, then opens it in a new tab. The tab is opened before the
 * request so popup blockers see a direct click; it is closed again if the request fails.
 */
export function OpenPreviewButton({ id, ready }: { id: string; ready: boolean }) {
  const [pending, start] = useTransition();
  return (
    <Button
      disabled={!ready || pending}
      title={ready ? undefined : "The preview opens once it is ready."}
      onClick={() => {
        const tab = window.open("", "_blank");
        if (tab) tab.opener = null;
        start(async () => {
          const res = await openTask(id);
          const url = res.ok ? res.data?.url : undefined;
          if (!url || !/^https?:\/\//.test(url)) {
            tab?.close();
            toast.error(res.error ?? "Could not open the preview.");
            return;
          }
          if (tab) tab.location.href = url;
          else window.location.assign(url); // popups blocked: open it here instead
        });
      }}
    >
      <ExternalLink aria-hidden />
      {pending ? "Opening…" : "Open preview"}
    </Button>
  );
}

export function ApproveButton({ taskId, slug, sha256 }: { taskId: string; slug: string; sha256: string }) {
  const [pending, start] = useTransition();
  return (
    <Button
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await approveConfig(taskId, slug, sha256);
          if (res.ok) toast.success("Approved. The runner starts the preview now.");
          else toast.error(res.error ?? "Could not approve the config.");
        })
      }
    >
      <Check aria-hidden />
      {pending ? "Approving…" : "Approve and run"}
    </Button>
  );
}

/** Lets a fork PR preview run its current head (contract m5 §3.3). */
export function ApproveCommitButton({ taskId, sha }: { taskId: string; sha: string }) {
  const [pending, start] = useTransition();
  return (
    <Button
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await approveCommit(taskId, sha);
          if (res.ok) toast.success(`Commit ${sha.slice(0, 7)} approved. The runner updates the preview now.`);
          else toast.error(res.error ?? "Could not approve the commit.");
        })
      }
    >
      <Check aria-hidden />
      {pending ? "Approving…" : "Approve commit"}
    </Button>
  );
}
