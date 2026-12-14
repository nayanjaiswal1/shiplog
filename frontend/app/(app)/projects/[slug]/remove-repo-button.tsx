"use client";

import { Trash2 } from "lucide-react";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@/shared/ui/button";
import { removeRepo } from "../../actions";

export function RemoveRepoButton({ slug, repoId, name }: { slug: string; repoId: string; name: string }) {
  const [pending, start] = useTransition();
  return (
    <Button
      variant="ghost"
      size="icon"
      aria-label={`Remove ${name}`}
      title={`Remove ${name}`}
      disabled={pending}
      onClick={() => {
        if (!window.confirm(`Remove ${name}? Its synced history is deleted; syncing again restores it.`)) return;
        start(async () => {
          const res = await removeRepo(slug, repoId);
          if (res.ok) toast.success(`Removed ${name}`);
          else toast.error(res.error ?? "Could not remove the repo.");
        });
      }}
    >
      <Trash2 aria-hidden />
    </Button>
  );
}
