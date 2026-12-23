"use client";

import { useOptimistic, useTransition } from "react";
import { toast } from "sonner";
import { Segmented } from "@nayanjaiswal1/kit/ui/segmented";
import { setPrPreviews } from "./actions";

const OPTIONS = [
  { value: "on", label: "On" },
  { value: "off", label: "Off" },
] as const;

/** The project's "PR previews" switch (owners and admins). */
export function PrPreviewsSwitch({ slug, enabled }: { slug: string; enabled: boolean }) {
  const [pending, start] = useTransition();
  const [value, setValue] = useOptimistic(enabled);
  return (
    <div aria-busy={pending} className={pending ? "opacity-70" : undefined}>
      <Segmented<"on" | "off">
        ariaLabel="PR previews"
        options={OPTIONS}
        value={value ? "on" : "off"}
        showLabels
        onChange={(v) => {
          const next = v === "on";
          if (next === value || pending) return;
          start(async () => {
            setValue(next);
            const res = await setPrPreviews(slug, next);
            if (res.ok) toast.success(next ? "PR previews on: each open PR gets its own preview" : "PR previews off: their previews are being removed");
            else toast.error(res.error ?? "Could not change PR previews.");
          });
        }}
      />
    </div>
  );
}
