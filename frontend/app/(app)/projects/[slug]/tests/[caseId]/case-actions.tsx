"use client";

import { Play, Trash2 } from "lucide-react";
import { useRouter } from "next/navigation";
import { useTransition } from "react";
import { toast } from "sonner";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { deleteTestCase, runTests } from "../../../../actions";

export function CaseActions({ slug, caseId, code, canRun }: { slug: string; caseId: string; code: string; canRun: boolean }) {
  const router = useRouter();
  const [pending, start] = useTransition();
  return (
    <div className="flex gap-2">
      <Button
        disabled={pending || !canRun}
        onClick={() =>
          start(async () => {
            const res = await runTests(slug, { case_ids: [caseId] });
            if (res.ok && res.data) router.push(`/projects/${slug}/tests/runs/${res.data.run_id}`);
            else toast.error(res.error ?? "Could not start the test.");
          })
        }
      >
        <Play aria-hidden />
        Run test
      </Button>
      <Button
        variant="outline"
        size="icon"
        aria-label={`Delete ${code}`}
        title={`Delete ${code}`}
        disabled={pending}
        onClick={() => {
          if (!window.confirm(`Delete ${code}? Its run history is deleted too.`)) return;
          start(async () => {
            const res = await deleteTestCase(slug, caseId);
            if (!res.ok) {
              toast.error(res.error ?? "Could not delete the test.");
              return;
            }
            toast.success(`Deleted ${code}`);
            router.push(`/projects/${slug}/tests`);
          });
        }}
      >
        <Trash2 aria-hidden />
      </Button>
    </div>
  );
}
