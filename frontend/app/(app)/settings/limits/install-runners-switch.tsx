"use client";

import { useOptimistic, useTransition } from "react";
import { toast } from "sonner";
import { Segmented } from "@nayanjaiswal1/kit/ui/segmented";
import { setInstallRunners } from "./actions";

const OPTIONS = [
  { value: "on", label: "Use them" },
  { value: "off", label: "Don't use" },
] as const;

/** The workspace's "Use the install's shared runners" switch (owners and admins). */
export function InstallRunnersSwitch({ enabled }: { enabled: boolean }) {
  const [pending, start] = useTransition();
  const [value, setValue] = useOptimistic(enabled);
  return (
    <div aria-busy={pending} className={pending ? "opacity-70" : undefined}>
      <Segmented<"on" | "off">
        ariaLabel="Use the install's shared runners"
        options={OPTIONS}
        value={value ? "on" : "off"}
        showLabels
        onChange={(v) => {
          const next = v === "on";
          if (next === value || pending) return;
          start(async () => {
            setValue(next);
            const res = await setInstallRunners(next);
            if (res.ok) toast.success(next ? "Shared runners can take this workspace's tasks" : "Shared runners take no new tasks of this workspace");
            else toast.error(res.error ?? "Could not change the setting.");
          });
        }}
      />
    </div>
  );
}
