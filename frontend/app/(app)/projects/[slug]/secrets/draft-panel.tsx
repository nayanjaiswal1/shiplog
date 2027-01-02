"use client";

import { useEffect, useState, useTransition } from "react";
import Link from "next/link";
import { CircleAlert, ExternalLink, FileCode2, Loader2, Sparkles } from "lucide-react";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { CopyButton } from "@nayanjaiswal1/kit/ui/copy-button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import type { AgentKey, Draft } from "@/lib/types";
import { AGENT_NAME } from "../../../tasks/labels";
import { SELECT } from "../../../tasks/task-settings";
import { draftConfig, loadDraft } from "./actions";
import { defaultModel, draftError, type DraftError } from "./draft";

// UTC on server and client alike, so hydration matches.
const time = new Intl.DateTimeFormat("en", { dateStyle: "medium", timeStyle: "short", timeZone: "UTC" });

/**
 * "Draft it for me" (contracts m7 §8.4): the model reads the repo's README, manifests and Dockerfiles through
 * GitHub and writes a .shiplog/preview.yml. Nothing runs: the person commits it, then it is approved as usual.
 */
export function DraftPanel({
  slug,
  repos,
  keys,
  keysError,
  initial,
}: {
  slug: string;
  repos: string[];
  /** Keys the caller may use for this project; undefined when they could not be loaded. */
  keys: AgentKey[] | undefined;
  keysError?: string;
  initial: { repo: string; draft: Draft | null; error?: string };
}) {
  const [repo, setRepo] = useState(initial.repo);
  const [keyId, setKeyId] = useState(keys?.[0]?.id ?? "");
  const [model, setModel] = useState("");
  const [draft, setDraft] = useState(initial.draft);
  const [loadError, setLoadError] = useState(initial.error ?? "");
  const [error, setError] = useState<DraftError | null>(null);
  const [loading, startLoad] = useTransition();
  const [drafting, startDraft] = useTransition();
  const seconds = useElapsed(drafting);

  const key = keys?.find((k) => k.id === keyId);
  const fallback = key ? defaultModel(key) : null;

  function pickRepo(next: string) {
    setRepo(next);
    setError(null);
    setLoadError("");
    startLoad(async () => {
      const res = await loadDraft(slug, next);
      if (res.ok) setDraft(res.data ?? null);
      else {
        setDraft(null);
        setLoadError(res.error ?? "Could not load the stored draft.");
      }
    });
  }

  function submit(e: React.FormEvent) {
    e.preventDefault();
    if (key && !model.trim() && fallback === null) {
      setError({ field: "model", message: "Name a model for this Codex key." });
      document.getElementById("draft-model")?.focus();
      return;
    }
    setError(null);
    startDraft(async () => {
      const res = await draftConfig(slug, { repo, key_id: keyId, model });
      if (res.ok && res.data) {
        setDraft(res.data);
        setLoadError("");
        return;
      }
      const err = draftError(res);
      setError(err);
      if (err.field) document.getElementById(`draft-${err.field === "key_id" ? "key" : err.field}`)?.focus();
    });
  }

  if (repos.length === 0) {
    return (
      <EmptyState icon={<FileCode2 />} title="No repos yet" action={<Button asChild variant="outline"><Link href={`/projects/${slug}`} className="hover:no-underline">Add a repo</Link></Button>}>
        Add a repo to this project, then draft its preview config here.
      </EmptyState>
    );
  }

  const busy = loading || drafting;
  return (
    <div className="flex flex-col gap-6 p-4">
      <form onSubmit={submit} noValidate aria-busy={drafting} className="grid gap-4 sm:grid-cols-2 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_auto] lg:items-start">
        <Field id="draft-repo" label="Repo" error={error?.field === "repo" ? error.message : undefined}>
          {(a) => (
            <select {...a} value={repo} disabled={busy} onChange={(e) => pickRepo(e.target.value)} className={`${SELECT} font-mono`}>
              {repos.map((r) => (
                <option key={r} value={r}>
                  {r}
                </option>
              ))}
            </select>
          )}
        </Field>
        {keys === undefined ? (
          <p role="alert" className="alert-error self-end">
            <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
            {keysError ?? "Could not load your keys."}
          </p>
        ) : keys.length === 0 ? (
          <div className="flex flex-col gap-2 text-sm">
            <span className="font-medium">Key</span>
            <p className="text-muted-foreground">
              No key you can use here. <Link href="/settings/coding-agents">Add one in Settings → Coding agents</Link>
            </p>
          </div>
        ) : (
          <Field id="draft-key" label="Key" error={error?.field === "key_id" ? error.message : undefined}>
            {(a) => (
              <select {...a} value={keyId} disabled={drafting} onChange={(e) => setKeyId(e.target.value)} className={SELECT}>
                {keys.map((k) => (
                  <option key={k.id} value={k.id}>
                    {`${k.name} (${AGENT_NAME[k.provider]}, …${k.last4})`}
                  </option>
                ))}
              </select>
            )}
          </Field>
        )}
        <Field
          id="draft-model"
          label="Model (optional)"
          hint={fallback ? `Empty uses ${fallback}.` : key ? "Required for this Codex key." : undefined}
          error={error?.field === "model" ? error.message : undefined}
        >
          {(a) => (
            <Input
              {...a}
              name="model"
              list={key?.limits.models.length ? "draft-models" : undefined}
              autoComplete="off"
              spellCheck={false}
              autoCapitalize="none"
              maxLength={100}
              value={model}
              disabled={drafting}
              onChange={(e) => setModel(e.target.value)}
              placeholder={fallback ? `${fallback}…` : "gpt-5…"}
              className="font-mono"
            />
          )}
        </Field>
        {key?.limits.models.length ? (
          <datalist id="draft-models">
            {key.limits.models.map((m) => (
              <option key={m} value={m} />
            ))}
          </datalist>
        ) : null}
        <Button type="submit" disabled={drafting || loading || !key} className="w-full sm:col-span-2 lg:col-span-1 lg:mt-6 lg:w-auto">
          {drafting ? <Loader2 aria-hidden className="motion-safe:animate-spin" /> : <Sparkles aria-hidden />}
          {drafting ? "Drafting…" : "Draft it for me"}
        </Button>
      </form>

      <output className={drafting ? "text-sm text-muted-foreground" : "sr-only"}>
        {drafting ? `Reading ${repo} on GitHub and asking the model: ${seconds} s, up to 100 s.` : ""}
      </output>

      {error && !error.field ? (
        <div role="alert" className="alert-error flex-col">
          <span className="flex items-start gap-2">
            <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
            {error.message}
          </span>
          {error.detail ? <pre className="w-full max-h-48 text-xs whitespace-pre-wrap break-words">{error.detail}</pre> : null}
        </div>
      ) : null}

      {loading ? (
        <output className="flex items-center gap-2 text-sm text-muted-foreground">
          <Loader2 aria-hidden className="size-4 motion-safe:animate-spin" />
          Loading the stored draft of {repo}…
        </output>
      ) : loadError ? (
        <p role="alert" className="alert-error">
          <CircleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          {loadError}
        </p>
      ) : draft ? (
        <DraftResult draft={draft} />
      ) : (
        <p className="flex items-start gap-2 text-sm text-muted-foreground">
          <FileCode2 aria-hidden className="mt-0.5 size-4 shrink-0" />
          No draft for {repo} yet. The model reads its README, manifests and Dockerfiles through GitHub, never .env files, and runs nothing.
        </p>
      )}
    </div>
  );
}

function DraftResult({ draft }: { draft: Draft }) {
  // Lists are never null in the contract; an older or partial answer still renders.
  const s = { services: draft.summary?.services ?? [], prepare: draft.summary?.prepare ?? [], data: draft.summary?.data ?? [], secrets: draft.summary?.secrets ?? [], checks: draft.summary?.checks ?? [] };
  return (
    <div className="flex min-w-0 flex-col gap-5">
      <p className="text-xs text-muted-foreground">
        <span className="font-mono break-all">{draft.repo}</span> at <span className="font-mono">{draft.ref}</span> (
        <span className="font-mono">{draft.commit.slice(0, 7)}</span>), by {AGENT_NAME[draft.agent] ?? draft.agent} <span className="font-mono">{draft.model}</span>
        {draft.created_by ? ` for @${draft.created_by.login}` : null}, <time dateTime={draft.created_at}>{`${time.format(new Date(draft.created_at))} UTC`}</time>
      </p>

      <section aria-labelledby="what-will-run" className="flex min-w-0 flex-col gap-3">
        <h3 id="what-will-run" className="font-medium">
          What will run
        </h3>
        {s.services.length === 0 ? (
          <p className="text-sm text-muted-foreground">No services. Check the file before you use it.</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {s.services.map((svc) => (
              <li key={svc.name} className="flex min-w-0 flex-col gap-1 rounded-md border border-border px-3 py-2 text-sm">
                <span className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{svc.name}</span>
                  <span className="text-xs text-muted-foreground tabular-nums">port {svc.port}</span>
                  {svc.public ? <span className="chip chip-primary">Preview link</span> : null}
                </span>
                <code className="text-xs break-all">{svc.run}</code>
              </li>
            ))}
          </ul>
        )}
        <dl className="grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
          <SummaryList term="Prepare" items={s.prepare} code empty="Nothing to prepare" />
          <SummaryList term="Data" items={s.data} empty="No data services" />
          <SummaryList term="Secrets it reads" items={s.secrets} code empty="No secrets" />
          <SummaryList term="Checks" items={s.checks} empty="No checks" />
        </dl>
        {s.secrets.length ? <p className="text-sm text-muted-foreground">Add these under Project secrets below before the first preview.</p> : null}
      </section>

      <section aria-labelledby="draft-yaml" className="flex min-w-0 flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 id="draft-yaml" className="font-mono text-sm font-medium">
            .shiplog/preview.yml
          </h3>
          <div className="flex flex-wrap gap-2">
            <CopyButton value={draft.body} label="Copy" />
            {draft.new_file_url ? (
              <Button asChild size="sm">
                <a href={draft.new_file_url} target="_blank" rel="noreferrer" className="hover:no-underline">
                  <ExternalLink aria-hidden />
                  Create the file on GitHub
                  <span className="sr-only">(opens in a new tab)</span>
                </a>
              </Button>
            ) : null}
          </div>
        </div>
        <pre className="max-h-[28rem] text-xs">
          <code>{draft.body}</code>
        </pre>
        <p className="text-sm text-muted-foreground">
          {draft.new_file_url ? null : "The file is too long for a GitHub link: copy it into .shiplog/preview.yml in the repo. "}
          Nothing runs until the file is in the repo and an owner or admin approves it.
        </p>
      </section>
    </div>
  );
}

function SummaryList({ term, items, empty, code }: { term: string; items: string[]; empty: string; code?: boolean }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <dt className="text-xs text-muted-foreground">{term}</dt>
      {items.length === 0 ? (
        <dd className="text-muted-foreground">{empty}</dd>
      ) : (
        items.map((i) => (
          <dd key={i} className={code ? "font-mono text-xs break-all" : undefined}>
            {i}
          </dd>
        ))
      )}
    </div>
  );
}

/** Whole seconds since `running` turned true; 0 while it is false. */
function useElapsed(running: boolean): number {
  const [seconds, setSeconds] = useState(0);
  useEffect(() => {
    if (!running) return;
    const start = Date.now();
    const id = setInterval(() => setSeconds(Math.floor((Date.now() - start) / 1000)), 1000);
    return () => {
      clearInterval(id);
      setSeconds(0);
    };
  }, [running]);
  return seconds;
}
