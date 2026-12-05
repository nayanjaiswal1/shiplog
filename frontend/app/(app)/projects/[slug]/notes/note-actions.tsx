"use client";

import Link from "next/link";
import { RefreshCw, Send, Sparkles } from "lucide-react";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { CopyButton } from "@nayanjaiswal1/kit/ui/copy-button";
import type { ReleaseNote } from "@/lib/types";
import { generateReleaseNotes, polishReleaseNotes, publishReleaseNotes } from "../../../actions";

/** Shows notes version id: the URL keeps the tag and repo, drops the history page. */
function useShowNote() {
  const router = useRouter();
  const pathname = usePathname();
  const params = useSearchParams();
  return (id: number) => {
    const next = new URLSearchParams(params);
    next.delete("cursor");
    next.set("note", String(id));
    router.push(`${pathname}?${next}`);
  };
}

export function GenerateButton({ slug, repoId, tag, label, variant }: { slug: string; repoId: string; tag: string; label: string; variant?: "outline" }) {
  const show = useShowNote();
  const [pending, start] = useTransition();
  return (
    <Button
      variant={variant}
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await generateReleaseNotes(slug, { repo_id: repoId, tag });
          if (!res.ok || !res.data) {
            toast.error(res.error ?? "Could not generate the notes.");
            return;
          }
          show(res.data.id);
        })
      }
    >
      <RefreshCw aria-hidden className={pending ? "motion-safe:animate-spin" : undefined} />
      {pending ? "Generating…" : label}
    </Button>
  );
}

export function NoteActions({ slug, note, manage, aiReady }: { slug: string; note: ReleaseNote; manage: boolean; aiReady: boolean }) {
  const show = useShowNote();
  const [polishing, startPolish] = useTransition();
  const [publishing, startPublish] = useTransition();
  const busy = polishing || publishing;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap gap-2">
        {manage ? (
          <Button
            disabled={busy}
            onClick={() =>
              startPublish(async () => {
                const res = await publishReleaseNotes(slug, note.id);
                if (!res.ok) {
                  toast.error(res.error ?? "Could not publish the notes.");
                  return;
                }
                toast.success(`Published the ${note.tag} release on GitHub`);
              })
            }
          >
            <Send aria-hidden />
            {publishing ? "Publishing…" : note.published_at ? "Publish again" : "Publish to GitHub"}
          </Button>
        ) : null}
        <GenerateButton slug={slug} repoId={note.repo_id} tag={note.tag} label="Regenerate" variant="outline" />
        <Button
          variant="outline"
          disabled={busy || !aiReady}
          onClick={() =>
            startPolish(async () => {
              const res = await polishReleaseNotes(slug, note.id);
              if (!res.ok || !res.data) {
                toast.error(res.error ?? "Could not polish the notes.");
                return;
              }
              toast.success("Saved the AI-polished version");
              show(res.data.id);
            })
          }
        >
          <Sparkles aria-hidden />
          {polishing ? "Polishing… (up to a minute)" : "Polish with AI"}
        </Button>
        <CopyButton value={note.body} label="Copy Markdown" size="default" />
      </div>
      <p className="text-xs text-muted-foreground">
        {aiReady ? (
          "AI polish rewrites the words only; a version that changes a link is discarded."
        ) : (
          <>
            AI polish needs a model.{" "}
            <Link href="/settings/ai" className="underline underline-offset-2">
              Add your Anthropic API key
            </Link>
            .
          </>
        )}
        {manage ? null : " Owners and admins publish notes to GitHub."}
      </p>
    </div>
  );
}
