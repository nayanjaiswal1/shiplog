"use client";

import { useState, useTransition } from "react";
import { CircleAlert, Eye, ShieldCheck, Unplug } from "lucide-react";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import type { OAuthRequest, WorkspaceSummary } from "@/lib/types";
import { approveConnection } from "./actions";

const GRANTS = [
  { icon: Eye, text: "Read projects, releases, changes and test gaps in the workspace you pick." },
  { icon: ShieldCheck, text: "Cannot change shiplog or write to GitHub." },
  { icon: Unplug, text: "Disconnect it any time in Settings, MCP access." },
] as const;

export function ConsentForm({ request, workspaces, denyUrl, host }: { request: OAuthRequest; workspaces: WorkspaceSummary[]; denyUrl: string; host: string }) {
  const [workspaceId, setWorkspaceId] = useState((workspaces.find((w) => w.active) ?? workspaces[0])?.id ?? "");
  const [error, setError] = useState<string | null>(null);
  const [pending, start] = useTransition();

  function allow() {
    setError(null);
    start(async () => {
      // Success navigates away to the app; only failures come back.
      const res = await approveConnection(request, workspaceId);
      setError(res.error ?? "Could not connect the app.");
    });
  }

  return (
    <div className="flex flex-col gap-6">
      <fieldset className="flex flex-col gap-3">
        <legend className="mb-3 text-sm font-medium">Workspace it can read</legend>
        {workspaces.length === 0 ? (
          <p className="alert-warning">You have no workspaces. Reload the page, or sign in again.</p>
        ) : (
          <div className="flex flex-col gap-2">
            {workspaces.map((w) => (
              // eslint-disable-next-line jsx-a11y/label-has-associated-control -- wraps its radio; the text is the workspace name below
              <label
                key={w.id}
                className="flex min-h-11 cursor-pointer items-center gap-3 rounded-md border border-border px-3 py-2.5 transition-colors hover:bg-muted/50 has-checked:border-primary has-checked:bg-primary/5"
              >
                <input
                  type="radio"
                  name="workspace"
                  value={w.id}
                  checked={workspaceId === w.id}
                  onChange={() => setWorkspaceId(w.id)}
                  className="size-4 shrink-0 accent-primary"
                />
                <span className="flex min-w-0 flex-col">
                  <span className="truncate font-medium">{w.name}</span>
                  <span className="truncate text-xs text-muted-foreground">
                    {w.personal ? "Personal" : w.github_account ? `@${w.github_account}, ${w.role}` : w.role}
                  </span>
                </span>
              </label>
            ))}
          </div>
        )}
      </fieldset>

      <ul className="flex flex-col gap-2.5 text-sm">
        {GRANTS.map(({ icon: Icon, text }) => (
          <li key={text} className="flex items-start gap-2.5">
            <Icon aria-hidden className="mt-0.5 size-4 shrink-0 text-primary" />
            <span>{text}</span>
          </li>
        ))}
      </ul>

      {error ? (
        <p role="alert" className="alert-error">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          {error}
        </p>
      ) : null}

      <div className="flex flex-col gap-3">
        <Button size="lg" onClick={allow} disabled={pending || !workspaceId}>
          {pending ? "Connecting…" : "Allow access"}
        </Button>
        <Button asChild size="lg" variant="outline">
          <a href={denyUrl} className="hover:no-underline">
            Cancel
          </a>
        </Button>
        {host ? (
          <p className="text-center text-xs text-muted-foreground">
            Either way you return to <span className="font-medium text-foreground [overflow-wrap:anywhere]">{host}</span>.
          </p>
        ) : null}
      </div>
    </div>
  );
}
