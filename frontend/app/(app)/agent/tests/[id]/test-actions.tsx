"use client";

import { Download, Play, Trash2 } from "lucide-react";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { deleteUiTest, exportUiTest, runUiTest } from "../../../actions";

export function TestActions({ id, name }: { id: string; name: string }) {
  const [pending, start] = useTransition();
  return (
    <div className="flex flex-wrap gap-2">
      <Button
        variant="ghost"
        disabled={pending}
        onClick={() => {
          if (!window.confirm(`Delete "${name}" and its run history? This cannot be undone.`)) return;
          start(async () => {
            const res = await deleteUiTest(id);
            if (res && !res.ok) toast.error(res.error ?? "Could not delete the test.");
          });
        }}
      >
        <Trash2 aria-hidden />
        Delete
      </Button>
      <Button
        variant="outline"
        disabled={pending}
        onClick={() =>
          start(async () => {
            const res = await exportUiTest(id);
            if (!res.ok || !res.data) {
              toast.error(res.error ?? "Could not export the test.");
              return;
            }
            const href = URL.createObjectURL(new Blob([res.data.content], { type: "text/typescript" }));
            const a = Object.assign(document.createElement("a"), { href, download: res.data.filename });
            a.click();
            URL.revokeObjectURL(href);
          })
        }
      >
        <Download aria-hidden />
        Playwright file
      </Button>
      <Button
        disabled={pending}
        onClick={() =>
          start(async () => {
            const res = await runUiTest(id);
            if (res.ok) toast.success("Queued. Results appear below.");
            else toast.error(res.error ?? "Could not start the run.");
          })
        }
      >
        <Play aria-hidden />
        {pending ? "Working…" : "Run test"}
      </Button>
    </div>
  );
}
