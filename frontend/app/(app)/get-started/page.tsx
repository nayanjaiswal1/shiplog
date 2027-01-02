import type { Metadata } from "next";
import Link from "next/link";
import { ArrowRight, CircleCheck, CircleX, Clock, ExternalLink, ListChecks } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { RefreshPoller } from "@nayanjaiswal1/kit/ui/refresh-poller";
import type { SetupCheck, SetupChecks } from "@/lib/types";

export const metadata: Metadata = { title: "Get started" };

const STATUS: Record<SetupCheck["status"], { label: string; chip: string; icon: typeof CircleCheck; tone: string }> = {
  ok: { label: "Done", chip: "chip-success", icon: CircleCheck, tone: "text-success" },
  failed: { label: "Needs you", chip: "chip-danger", icon: CircleX, tone: "text-destructive" },
  pending: { label: "Waiting", chip: "chip-muted", icon: Clock, tone: "text-muted-foreground" },
};

/** The first-run checks of the current workspace (contracts m7 §3.6, §8.3). */
export default async function GetStartedPage() {
  const checks = await apiGet<SetupChecks>("/api/setup/checks");
  const items = checks.items ?? [];
  const done = items.filter((i) => i.status === "ok").length;

  return (
    <>
      {/* A runner reports its checks on its next poll: keep the page fresh while one is waiting. */}
      <RefreshPoller active={items.some((i) => i.status === "pending")} intervalMs={5_000} />
      <PageHeader
        title="Get started"
        description="What this workspace needs before a preview can run. Each row says what was seen and where to fix it."
        meta={items.length ? <p className="text-sm text-muted-foreground tabular-nums">{`${done} of ${items.length} done`}</p> : null}
      />

      {checks.ready ? (
        <div className="card-base mb-6 flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:justify-between">
          <p className="flex items-start gap-2 text-sm">
            <CircleCheck aria-hidden className="mt-0.5 size-4 shrink-0 text-success" />
            Everything is ready. Open a project&rsquo;s Preview settings to draft its config, then start a preview.
          </p>
          <Link href="/tasks" className="inline-flex min-h-11 items-center gap-1 text-sm font-medium lg:min-h-0">
            Go to tasks
            <ArrowRight aria-hidden className="size-4" />
          </Link>
        </div>
      ) : null}

      {items.length === 0 ? (
        <div className="card-base">
          <EmptyState icon={<ListChecks />} title="No checks to show">
            The server sent no checks. Reload the page; if it stays empty, the backend is older than this dashboard.
          </EmptyState>
        </div>
      ) : (
        <ol className="card-base divide-y divide-border">
          {items.map((item) => {
            const s = STATUS[item.status] ?? STATUS.pending;
            const Icon = s.icon;
            return (
              <li key={item.id} className="flex flex-col gap-3 px-4 py-4 sm:flex-row sm:items-start">
                <div className="flex min-w-0 flex-1 items-start gap-3">
                  <Icon aria-hidden className={`mt-0.5 size-5 shrink-0 ${s.tone}`} />
                  <div className="flex min-w-0 flex-col gap-1">
                    <span className="flex flex-wrap items-center gap-2">
                      <span className="font-medium">{item.title}</span>
                      <span className={`chip ${s.chip}`}>{s.label}</span>
                    </span>
                    {item.detail ? <p className="text-sm break-words text-muted-foreground">{item.detail}</p> : null}
                  </div>
                </div>
                {item.action && item.status !== "ok" ? <CheckAction href={item.action} /> : null}
              </li>
            );
          })}
        </ol>
      )}
    </>
  );
}

/** A dashboard path in this tab; a GitHub URL in a new one. */
function CheckAction({ href }: { href: string }) {
  const cls = "inline-flex min-h-11 shrink-0 items-center gap-1 self-start pl-8 text-sm font-medium sm:pl-0 lg:min-h-0";
  if (href.startsWith("/") && !href.startsWith("//")) {
    return (
      <Link href={href} className={cls}>
        Fix it
        <ArrowRight aria-hidden className="size-4" />
      </Link>
    );
  }
  if (!href.startsWith("https://")) return null;
  return (
    <a href={href} target="_blank" rel="noreferrer" className={cls}>
      Open on GitHub
      <ExternalLink aria-hidden className="size-4" />
      <span className="sr-only">(opens in a new tab)</span>
    </a>
  );
}
