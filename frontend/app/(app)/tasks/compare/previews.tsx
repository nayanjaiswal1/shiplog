"use client";

import { ExternalLink, MonitorPlay } from "lucide-react";
import { useState, useTransition } from "react";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Segmented } from "@nayanjaiswal1/kit/ui/segmented";
import { openTask } from "../actions";

/**
 * The preview is the project's own untrusted page: it may run scripts, forms and popups on its own origin, but never
 * navigate the dashboard around it (no allow-top-navigation).
 */
const PREVIEW_SANDBOX =
  "allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-modals allow-downloads";

type Side = { id: string; number: number; title: string; ready: boolean; previewable: boolean };
type Opened = { url: string } | { error: string } | null;

/**
 * Both previews side by side from 768 px, one at a time with a switch below. Each opens with the one-time link of
 * POST /api/tasks/{id}/open, on request, because a link is spent when it loads.
 */
export function Previews({ a, b }: { a: Side; b: Side }) {
  const [shown, setShown] = useState<"a" | "b">("a");
  const [opened, setOpened] = useState<{ a: Opened; b: Opened }>({ a: null, b: null });
  const [pending, start] = useTransition();
  const sides = { a, b };
  const canOpen = (s: Side) => s.previewable && s.ready;

  function openBoth() {
    start(async () => {
      const load = async (s: Side): Promise<Opened> => {
        if (!canOpen(s)) return null;
        const res = await openTask(s.id);
        const url = res.ok ? res.data?.url : undefined;
        return url && /^https?:\/\//.test(url) ? { url } : { error: res.error ?? "Could not open this preview." };
      };
      const [x, y] = await Promise.all([load(a), load(b)]);
      setOpened({ a: x, b: y });
    });
  }

  const anyOpenable = canOpen(a) || canOpen(b);
  return (
    <section aria-labelledby="previews" className="card-base min-w-0 overflow-hidden">
      <div className="card-header flex-wrap gap-2">
        <h2 id="previews">Previews</h2>
        <Button size="sm" onClick={openBoth} disabled={!anyOpenable || pending}>
          <MonitorPlay aria-hidden />
          {pending ? "Opening…" : opened.a || opened.b ? "Reload both" : "Open both previews"}
        </Button>
      </div>
      <div className="flex justify-center border-b border-border p-2 md:hidden">
        <Segmented<"a" | "b">
          ariaLabel="Preview to show"
          options={[
            { value: "a", label: `#${a.number}` },
            { value: "b", label: `#${b.number}` },
          ]}
          value={shown}
          showLabels
          onChange={setShown}
        />
      </div>
      <div className="grid md:grid-cols-2 md:divide-x md:divide-border">
        {(["a", "b"] as const).map((k) => {
          const s = sides[k];
          const o = opened[k];
          return (
            <div key={k} className={`min-w-0 flex-col ${shown === k ? "flex" : "hidden"} md:flex`}>
              <p className="flex min-w-0 items-center gap-2 px-4 py-2 text-sm">
                <span className="font-mono text-xs text-muted-foreground tabular-nums">#{s.number}</span>
                <span className="truncate font-medium">{s.title}</span>
                {o && "url" in o ? (
                  <a href={o.url} target="_blank" rel="noopener noreferrer" className="ml-auto inline-flex shrink-0 items-center gap-1 text-xs">
                    <ExternalLink aria-hidden className="size-3.5" />
                    New tab
                  </a>
                ) : null}
              </p>
              {o && "url" in o ? (
                <iframe src={o.url} sandbox={PREVIEW_SANDBOX} title={`Preview of task #${s.number}`} className="h-[70dvh] w-full border-0 bg-background" />
              ) : (
                <div className="flex h-48 items-center justify-center px-4 text-center text-sm text-muted-foreground md:h-[70dvh]">
                  {o && "error" in o ? (
                    <span className="text-destructive">{o.error}</span>
                  ) : !s.previewable ? (
                    "This task has no preview."
                  ) : !s.ready ? (
                    "The preview opens once the task is ready."
                  ) : (
                    "Open both previews to load them here."
                  )}
                </div>
              )}
            </div>
          );
        })}
      </div>
    </section>
  );
}
