"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { Play } from "lucide-react";
import Link from "next/link";
import { useEffect, useMemo, useRef, useState, useTransition } from "react";
import { useForm, useWatch, type Path } from "react-hook-form";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Textarea } from "@nayanjaiswal1/kit/ui/textarea";
import { Modal } from "@/components/modal";
import type { AgentKey, ProjectSummary, ResolveResult } from "@/lib/types";
import { REPO_PATTERN, SLUG_PATTERN } from "@/lib/validation";
import { MAX_PROMPT_BYTES, promptBytes, usableKeys } from "../settings/coding-agents/rules";
import { createTask, projectRepos, resolveTask } from "./actions";
import { EMPTY_SETTINGS, isSettingsPath, mapFieldErrors, settingsBody, settingsSchema, type Instance, type SettingsValues } from "./settings-form";
import { SELECT, SettingsSection, WhatWillBeCreated } from "./task-settings";

const base = z.object({
  project: z.string().regex(SLUG_PATTERN, "Pick a project."),
  repo: z.string().regex(REPO_PATTERN, "Pick a repo."),
  // Git refuses these characters in branch and tag names.
  ref: z
    .string()
    .trim()
    .min(1, "Write a branch or tag.")
    .max(255, "Keep it under 255 characters.")
    .regex(/^[^\s~^:?*[\\]+$/, "A branch name has no spaces or ~ ^ : ? * [ \\."),
  title: z.string().trim().max(200, "Keep it under 200 characters."),
  prompt: z.string().refine((s) => promptBytes(s) <= MAX_PROMPT_BYTES, "Keep it under 32 KB."),
  key: z.string(),
});
type Values = z.infer<typeof base> & { settings: SettingsValues };
type RepoOption = { full_name: string; default_branch: string };
type ResolveState = { status: "idle" } | { status: "loading" } | { status: "error"; message: string } | { status: "ok"; result: ResolveResult };

/** How long the form waits after the last change before asking for "What will be created". */
const RESOLVE_DELAY_MS = 500;

type Props = (
  | { projects: ProjectSummary[]; moreProjects: boolean; project?: undefined }
  /** A fixed project (the project page): no project select. */
  | { project: { slug: string; name: string }; projects?: undefined; moreProjects?: undefined }
) & {
  /** The caller's visible Claude keys; a picker shows when more than one is usable in the picked project. */
  keys?: AgentKey[];
  /** Defaults and ceilings of memory and disk (GET /api/task-limits); without them the inputs only say "default". */
  instance?: Instance;
};

/** The Start preview button and its dialog: project, then repo, then branch, then title. */
export function StartPreview(props: Props) {
  const fixed = props.project;
  const projects = fixed ? [fixed] : props.projects;
  const dialog = useRef<HTMLDialogElement>(null);
  const latest = useRef("");
  const [repos, setRepos] = useState<RepoOption[] | null>(null);
  const [loadError, setLoadError] = useState("");
  // Shown inside the dialog: a modal <dialog> sits in the top layer, above any toast.
  const [submitError, setSubmitError] = useState("");
  const [loading, startLoading] = useTransition();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const checkSettings = useMemo(() => settingsSchema(props.instance), [props.instance]);
  const form = useForm<Values>({
    resolver: zodResolver(base.extend({ settings: checkSettings })),
    defaultValues: { project: "", repo: "", ref: "", title: "", prompt: "", key: "", settings: EMPTY_SETTINGS },
  });
  const { errors, isSubmitting } = form.formState;
  const [picked, repo, ref, settings] = useWatch({ control: form.control, name: ["project", "repo", "ref", "settings"] });
  const usable = usableKeys(props.keys ?? [], picked || fixed?.slug);

  // "What will be created": resolve once the inputs rest for RESOLVE_DELAY_MS. Locally invalid settings wait
  // until fixed; the key string makes the effect run only when the request would change.
  const [resolved, setResolved] = useState<ResolveState>({ status: "idle" });
  const resolveSeq = useRef(0);
  const settingsOk = checkSettings.safeParse(settings).success;
  const request =
    picked && repo && ref?.trim() && settingsOk ? JSON.stringify({ project: picked, repo, ref: ref.trim(), settings: settingsBody(settings) }) : "";
  useEffect(() => {
    const seq = ++resolveSeq.current;
    if (!request) return;
    const timer = setTimeout(async () => {
      setResolved({ status: "loading" });
      const res = await resolveTask(JSON.parse(request) as Parameters<typeof resolveTask>[0]);
      if (resolveSeq.current !== seq) return; // a newer change is on its way
      if (res.ok && res.data) {
        form.clearErrors("settings");
        setResolved({ status: "ok", result: res.data });
        return;
      }
      const mapped = mapFieldErrors(res.fieldErrors);
      const onSettings = mapped.inputs.filter(([p]) => isSettingsPath(p));
      for (const [path, message] of onSettings) form.setError(path as Path<Values>, { message });
      if (onSettings.length) setSettingsOpen(true);
      setResolved({
        status: "error",
        message: onSettings.length ? "Fix the settings above to see what will be created." : (res.error ?? "Could not check what will be created."),
      });
    }, RESOLVE_DELAY_MS);
    return () => clearTimeout(timer);
  }, [request, form]);

  function pickRepo(repo: RepoOption | undefined) {
    form.setValue("repo", repo?.full_name ?? "");
    // Keep a branch the user typed; otherwise follow the repo's default branch.
    if (!form.getFieldState("ref").isDirty) form.setValue("ref", repo?.default_branch ?? "");
  }

  function loadRepos(slug: string) {
    latest.current = slug;
    setRepos(null);
    setLoadError("");
    pickRepo(undefined);
    if (!slug) return;
    startLoading(async () => {
      const res = await projectRepos(slug);
      if (latest.current !== slug) return; // the user picked another project meanwhile
      if (!res.ok || !res.data) {
        setLoadError(res.error ?? "Could not load the project's repos.");
        return;
      }
      setRepos(res.data);
      pickRepo(res.data[0]);
    });
  }

  function open() {
    dialog.current?.showModal();
    const first = projects[0];
    if (!form.getValues("project") && first) {
      form.setValue("project", first.slug);
      loadRepos(first.slug);
    }
  }

  async function onSubmit(values: Values) {
    setSubmitError("");
    const prompt = values.prompt.trim() ? values.prompt : "";
    // The picker is hidden with one key or none: the API then picks (contracts §4.2 key choice).
    const key = prompt && usable.length > 1 && usable.some((k) => k.id === values.key) ? values.key : "";
    const { settings: s, ...rest } = values;
    const res = await createTask({ ...rest, title: values.title || values.ref, prompt, key, settings: settingsBody(s) });
    // On success the action redirects to the new task.
    if (res.ok) return;
    // 422 field errors go under their inputs; anything else (409 queue_full, no runner) is the form's error.
    const mapped = mapFieldErrors(res.fieldErrors);
    if (mapped.inputs.some(([p]) => isSettingsPath(p))) setSettingsOpen(true);
    mapped.inputs.forEach(([path, message], i) => form.setError(path as Path<Values>, { message }, { shouldFocus: i === 0 }));
    if (!mapped.inputs.length || mapped.other.length) setSubmitError(mapped.other.join(" ") || res.error || "Could not start the preview.");
  }

  const projectField = form.register("project");
  const repoField = form.register("repo");

  return (
    <>
      <Button onClick={open}>
        <Play aria-hidden />
        Start preview
      </Button>
      <Modal dialogRef={dialog} id="start-preview" title="Start preview">
        {projects.length === 0 ? (
          <div className="flex flex-col items-start gap-3 p-4 text-sm text-muted-foreground">
            <p>A preview runs one repo of a project. This workspace has no projects you can see yet.</p>
            <Button asChild variant="outline">
              <Link href="/projects" className="hover:no-underline">
                Go to projects
              </Link>
            </Button>
          </div>
        ) : (
          <form noValidate onSubmit={form.handleSubmit(onSubmit, (e) => e.settings && setSettingsOpen(true))} className="flex flex-col gap-4 p-4">
            {fixed ? (
              <p className="flex min-w-0 flex-col gap-1 text-sm">
                <span className="font-medium">Project</span>
                <span className="truncate text-muted-foreground">{fixed.name}</span>
                {errors.project?.message ? (
                  <span role="alert" className="text-destructive">
                    {errors.project.message}
                  </span>
                ) : null}
              </p>
            ) : (
            <Field
              id="sp-project"
              label="Project"
              hint={props.moreProjects ? "Showing your first 50 projects." : undefined}
              error={errors.project?.message}
            >
              {(a) => (
                <select
                  {...a}
                  {...projectField}
                  onChange={(e) => {
                    void projectField.onChange(e);
                    loadRepos(e.target.value);
                  }}
                  className={`${SELECT} font-mono`}
                >
                  {projects.map((p) => (
                    <option key={p.slug} value={p.slug}>
                      {p.name}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            )}
            <Field
              id="sp-repo"
              label="Repo"
              error={errors.repo?.message ?? (loadError || undefined)}
              hint={loading ? "Loading repos…" : repos?.length === 0 ? "This project has no repos. Add one on the project page." : undefined}
            >
              {(a) => (
                <select
                  {...a}
                  {...repoField}
                  onChange={(e) => {
                    void repoField.onChange(e);
                    pickRepo(repos?.find((r) => r.full_name === e.target.value));
                  }}
                  disabled={!repos?.length}
                  className={`${SELECT} font-mono`}
                >
                  {repos?.length ? null : <option value="">{loading ? "Loading…" : "No repos"}</option>}
                  {repos?.map((r) => (
                    <option key={r.full_name} value={r.full_name}>
                      {r.full_name}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <Field id="sp-ref" label="Branch" hint="A branch or tag. Defaults to the repo's default branch." error={errors.ref?.message}>
              {(a) => <Input {...a} {...form.register("ref")} placeholder="main…" autoComplete="off" autoCapitalize="none" spellCheck={false} className="font-mono" />}
            </Field>
            <Field id="sp-title" label="Title" hint="Optional. Defaults to the branch." error={errors.title?.message}>
              {(a) => <Input {...a} {...form.register("title")} placeholder="Checkout redesign…" autoComplete="off" />}
            </Field>
            <Field
              id="sp-prompt"
              label="What should Claude do?"
              hint="Optional. Claude starts on it once the preview runs, and you follow along on the task page."
              error={errors.prompt?.message}
            >
              {(a) => <Textarea {...a} {...form.register("prompt")} rows={3} placeholder="Make the checkout button green…" className="resize-y text-base sm:text-sm" />}
            </Field>
            {usable.length > 1 ? (
              <Field id="sp-key" label="Claude API key" hint="Used for this task's messages." error={errors.key?.message}>
                {(a) => (
                  <select {...a} {...form.register("key")} className={`${SELECT} font-mono`}>
                    <option value="">Choose automatically</option>
                    {usable.map((k) => (
                      <option key={k.id} value={k.id}>
                        {k.name} …{k.last4} ({k.scope === "workspace" ? "workspace" : "yours"})
                      </option>
                    ))}
                  </select>
                )}
              </Field>
            ) : null}
            <SettingsSection form={form} instance={props.instance} open={settingsOpen} onOpenChange={setSettingsOpen} />
            <WhatWillBeCreated state={request ? resolved : { status: "idle" }} />
            {submitError ? (
              <p role="alert" className="alert-error break-words">
                {submitError}
              </p>
            ) : null}
            <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
              <Button type="button" variant="outline" onClick={() => dialog.current?.close()}>
                Cancel
              </Button>
              <Button type="submit" disabled={isSubmitting || loading || !repos?.length}>
                {isSubmitting ? "Starting preview…" : "Start preview"}
              </Button>
            </div>
          </form>
        )}
      </Modal>
    </>
  );
}
