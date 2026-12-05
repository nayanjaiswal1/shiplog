"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState, useTransition } from "react";
import { Building2, Check, ChevronsUpDown, Settings2, User, Users } from "lucide-react";
import { toast } from "sonner";
import { useClickOutside } from "@nayanjaiswal1/kit/hooks/use-click-outside";
import { cn } from "@nayanjaiswal1/kit/lib/utils";
import { switchWorkspace } from "./actions";
import type { WorkspaceSummary } from "@/lib/types";

function WorkspaceIcon({ ws, className }: { ws: WorkspaceSummary; className?: string }) {
  const Icon = ws.personal ? User : ws.installed ? Building2 : Users;
  return <Icon aria-hidden className={cn("size-4 shrink-0", className)} />;
}

/** Shows the active workspace; opens a list to switch, plus links to manage. */
export function WorkspaceSwitcher({ items, invites, compact }: { items: WorkspaceSummary[]; invites: number; compact?: boolean }) {
  const router = useRouter();
  const [pending, start] = useTransition();
  const [open, setOpen] = useState(false);
  const ref = useClickOutside<HTMLDetailsElement>(() => setOpen(false));
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open]);
  const active = items.find((w) => w.active) ?? items[0];
  if (!active) return null;

  function close() {
    setOpen(false);
  }

  function pick(ws: WorkspaceSummary) {
    if (ws.active) {
      close();
      return;
    }
    start(async () => {
      const res = await switchWorkspace(ws.id);
      if (!res.ok) {
        toast.error(res.error ?? "Could not switch workspace.");
        return;
      }
      close();
      // A project slug from the old workspace may not exist in the new one.
      router.push("/projects");
    });
  }

  return (
    <details
      ref={ref}
      open={open}
      onToggle={(e) => setOpen(e.currentTarget.open)}
      className={cn("group relative min-w-0", compact ? "max-w-[11rem] flex-1" : "w-full")}
    >
      <summary
        aria-busy={pending}
        className="flex min-h-11 cursor-pointer list-none items-center gap-2 rounded-md border border-border bg-card px-3 text-sm font-medium transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring lg:min-h-9 [&::-webkit-details-marker]:hidden"
      >
        <WorkspaceIcon ws={active} className="text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate">{active.name}</span>
        {invites > 0 ? (
          <span className="chip chip-primary tabular-nums" title={`${invites} pending invite${invites === 1 ? "" : "s"}`}>
            {invites}
          </span>
        ) : null}
        <ChevronsUpDown aria-hidden className="size-4 shrink-0 text-muted-foreground" />
        <span className="sr-only">Switch workspace</span>
      </summary>
      <div
        className={cn(
          "absolute top-full z-toast mt-1 flex max-h-[70dvh] flex-col overflow-y-auto rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-lg",
          compact ? "left-0 w-72 max-w-[calc(100vw-2rem)]" : "inset-x-0",
        )}
      >
        <p className="px-2 pt-1.5 pb-1 text-xs font-medium text-muted-foreground">Workspaces</p>
        <ul className="flex flex-col">
          {items.map((ws) => (
            <li key={ws.id}>
              <button
                type="button"
                disabled={pending}
                aria-current={ws.active ? "true" : undefined}
                onClick={() => pick(ws)}
                className="flex min-h-11 w-full items-center gap-2 rounded-md px-2 text-left text-sm transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-60 lg:min-h-9"
              >
                <WorkspaceIcon ws={ws} className="text-muted-foreground" />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate font-medium">{ws.name}</span>
                  <span className="truncate text-xs text-muted-foreground">
                    {ws.personal ? "Personal" : ws.installed ? `GitHub @${ws.github_account}` : "Team"} · {ws.role}
                  </span>
                </span>
                {ws.active ? <Check aria-hidden className="size-4 shrink-0 text-primary" /> : null}
              </button>
            </li>
          ))}
        </ul>
        <div className="mt-1 flex flex-col border-t border-border pt-1">
          <Link
            href="/workspace"
            onClick={close}
            className="flex min-h-11 items-center gap-2 rounded-md px-2 text-sm text-foreground hover:bg-accent hover:no-underline lg:min-h-9"
          >
            <Settings2 aria-hidden className="size-4 text-muted-foreground" />
            Members and GitHub
          </Link>
          <Link
            href="/workspaces"
            onClick={close}
            className="flex min-h-11 items-center gap-2 rounded-md px-2 text-sm text-foreground hover:bg-accent hover:no-underline lg:min-h-9"
          >
            <Users aria-hidden className="size-4 text-muted-foreground" />
            {invites > 0 ? `New workspace · ${invites} invite${invites === 1 ? "" : "s"}` : "New workspace"}
          </Link>
        </div>
      </div>
    </details>
  );
}
