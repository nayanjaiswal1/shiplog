import type { Metadata } from "next";
import Link from "next/link";
import { BarChart3, KeyRound, ShieldCheck } from "lucide-react";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { DeleteButton } from "@/components/delete-button";
import type { AgentKey, Page, ProjectSummary } from "@/lib/types";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { deleteKey } from "./actions";
import { KeyDialog, ReplaceDialog } from "./key-dialogs";
import { AGENT_LABEL, PROVIDER_LABEL } from "../../tasks/labels";
import { PauseButton } from "./pause-button";
import { compactNumber, limitsSummary } from "./rules";

export const metadata: Metadata = { title: "Coding agents" };

export default async function CodingAgentsPage() {
  // ponytail: one page. The API caps keys at 20 per workspace and 20 per person, so the 50 a page holds
  // are every key the caller can see. Projects: the first 50 for the picker; a key keeps others it already has.
  const [keys, projects, ws] = await Promise.all([apiGet<Page<AgentKey>>("/api/agent-keys"), apiGet<Page<ProjectSummary>>("/api/projects"), activeWorkspace()]);
  const manage = canManage(ws);
  const items = keys.items ?? [];
  const workspaceKeys = items.filter((k) => k.scope === "workspace");
  const personalKeys = items.filter((k) => k.scope === "personal");
  const projectOptions = (projects.items ?? []).map((p) => ({ slug: p.slug, name: p.name }));
  const add = <KeyDialog canWorkspace={manage} projects={projectOptions} />;

  return (
    <>
      <PageHeader title="Coding agents" description="Claude Code (with an Anthropic API key) or Codex (with an OpenAI API key) edits the code of a running preview. Usage bills the key's own account.">
        {add}
      </PageHeader>

      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="flex min-w-0 flex-col gap-6">
          <KeySection
            id="workspace-keys"
            title="Workspace keys"
            note={manage ? "Every member's tasks can use these." : `Every member's tasks can use these. Owners and admins of ${ws.name} manage them.`}
            keys={workspaceKeys}
            projects={projectOptions}
            empty={manage ? "Add a workspace key so every member's tasks can run Claude Code or Codex." : "No workspace keys yet. Add your own key below, or ask an owner or admin to add one."}
            action={manage ? <KeyDialog scope="workspace" canWorkspace projects={projectOptions} /> : null}
          />
          <KeySection
            id="personal-keys"
            title="Your keys"
            note="Only you see these, and only your tasks use them."
            keys={personalKeys}
            projects={projectOptions}
            empty="Add a key of your own to use when there is no workspace key, or to keep your tasks on your own Anthropic or OpenAI account."
            action={<KeyDialog scope="personal" canWorkspace={manage} projects={projectOptions} />}
          />
        </div>

        <aside aria-labelledby="how-keys" className="card-base h-fit">
          <div className="card-header">
            <h2 id="how-keys" className="flex items-center gap-2">
              <ShieldCheck aria-hidden className="size-4" />
              How keys are kept
            </h2>
          </div>
          <ul className="flex list-disc flex-col gap-2 p-4 pl-8 text-sm text-muted-foreground">
            <li>The agent gets a pass that works for one turn of one task, never the key itself.</li>
            <li>Stopping a task or pausing a key cuts it off at once, even mid-turn.</li>
            <li>Keys are stored encrypted; only their last 4 characters are shown again.</li>
            <li>A task uses the key you pick, else your own key, else the workspace&rsquo;s, always of its agent&rsquo;s provider.</li>
          </ul>
        </aside>
      </div>
    </>
  );
}

function KeySection({
  id,
  title,
  note,
  keys,
  projects,
  empty,
  action,
}: {
  id: string;
  title: string;
  note: string;
  keys: AgentKey[];
  projects: { slug: string; name: string }[];
  empty: string;
  action: React.ReactNode;
}) {
  return (
    <section aria-labelledby={id} className="card-base min-w-0 overflow-hidden">
      <div className="card-header flex-wrap">
        <h2 id={id}>{title}</h2>
        <span className="text-sm text-muted-foreground">{note}</span>
      </div>
      {keys.length === 0 ? (
        <EmptyState icon={<KeyRound />} title="No keys" action={action}>
          {empty}
        </EmptyState>
      ) : (
        <ul className="divide-y divide-border">
          {keys.map((k) => (
            <KeyRow key={k.id} k={k} projects={projects} />
          ))}
        </ul>
      )}
    </section>
  );
}

function KeyRow({ k, projects }: { k: AgentKey; projects: { slug: string; name: string }[] }) {
  return (
    <li className="flex flex-col gap-3 p-4 sm:flex-row sm:items-start sm:justify-between">
      <div className="flex min-w-0 flex-col gap-1">
        <p className="flex min-w-0 flex-wrap items-center gap-2">
          <span className="truncate font-medium">{k.name}</span>
          <span className="font-mono text-sm text-muted-foreground">…{k.last4}</span>
          <span className="chip chip-muted" title={`Used by ${AGENT_LABEL[k.provider] ?? k.provider}`}>
            {PROVIDER_LABEL[k.provider] ?? k.provider}
          </span>
          {k.paused ? (
            <span className="chip chip-warning">
              <span aria-hidden className="size-1.5 rounded-pill bg-current" />
              Paused
            </span>
          ) : null}
        </p>
        <p className="text-sm text-muted-foreground">{limitsSummary(k.limits)}</p>
        <p className="min-w-0 break-words text-sm text-muted-foreground">{k.projects === null ? "All projects" : k.projects.map((p) => p.name).join(", ")}</p>
        <p className="text-sm tabular-nums">
          <span title={`${k.used_today.toLocaleString("en")} tokens`}>{compactNumber(k.used_today)}</span> tokens today
          {k.limits.day_tokens ? <span className="text-muted-foreground"> of {compactNumber(k.limits.day_tokens)}</span> : null}
        </p>
      </div>
      {k.can_manage ? (
        <div className="flex shrink-0 flex-wrap gap-2 sm:max-w-80 sm:justify-end">
          <PauseButton id={k.id} name={k.name} paused={k.paused} />
          <KeyDialog agentKey={k} canWorkspace={false} projects={projects} />
          <ReplaceDialog agentKey={k} />
          <Button asChild variant="outline" size="sm">
            <Link href={`/settings/coding-agents/${k.id}`} className="hover:no-underline">
              <BarChart3 aria-hidden />
              Usage
            </Link>
          </Button>
          <DeleteButton
            label="Delete"
            confirm={`Delete ${k.name}? Tasks using it will stop and ask for another key. Its usage history goes too. This cannot be undone.`}
            done={`Deleted ${k.name}`}
            run={deleteKey.bind(null, k.id)}
          />
        </div>
      ) : null}
    </li>
  );
}
