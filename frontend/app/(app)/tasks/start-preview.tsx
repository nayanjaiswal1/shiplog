"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { Play } from "lucide-react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { useEffect, useMemo, useRef, useState, useTransition } from "react";
import { useForm, useWatch, type Path } from "react-hook-form";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Textarea } from "@nayanjaiswal1/kit/ui/textarea";
import { Modal } from "@/components/modal";
import type { AgentKey, ProjectSummary, ResolveResult, RunnerPage, TaskTemplate } from "@/lib/types";
import { REPO_PATTERN, SLUG_PATTERN } from "@/lib/validation";
import { MAX_PROMPT_BYTES, promptBytes, usableKeys } from "../settings/coding-agents/rules";
import { createTask, projectRepos, projectTemplates, resolveTask } from "./actions";
import { AGENT_NAME, PROVIDER_LABEL } from "./labels";
import {
  EMPTY_SETTINGS,
  inheritedSettings,
  isSettingsPath,
  layerValues,
  mapFieldErrors,
  rebase,
  settingsBody,
  settingsSchema,
  templateLayers,
  type DuplicatePrefill,
  type Instance,
  type SettingsValues,
} from "./settings-form";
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
  template: z.string(),
  title: z.string().trim().max(200, "Keep it under 200 characters."),
  prompt: z.string().refine((s) => promptBytes(s) <= MAX_PROMPT_BYTES, "Keep it under 32 KB."),
  key: z.string(),
});
type Values = z.infer<typeof base> & { settings: SettingsValues };
type RepoOption = { full_name: string; default_branch: string };
type ResolveState = { status: "idle" } | { status: "loading" } | { status: "error"; message: string } | { status: "ok"; result: ResolveResult };
type TemplatesState =
  | { status: "idle" | "loading" }
  | { status: "error"; message: string }
  | { status: "ok"; project: TaskTemplate[]; workspace: TaskTemplate[]; builtin: TaskTemplate[]; more: boolean };

/** How long the form waits after the last change before asking for "What will be created". */
const RESOLVE_DELAY_MS = 500;

/**
 * Labels of the runners a workspace may use (contracts m4 §5.3): its own, and the install's when it allows them.
 * ponytail: from the first page of runners only; a label only on later pages can still be typed in.
 */
function usableLabels(runners: RunnerPage | undefined): string[] {
  const usable = (runners?.items ?? []).filter((r) => !r.shared || runners?.install_runners !== false);
  return [...new Set(usable.flatMap((r) => r.labels ?? []))].sort();
}

type Props = (
  | { projects: ProjectSummary[]; moreProjects: boolean; project?: undefined }
  /** A fixed project (the project page): no project select. */
  | { project: { slug: string; name: string }; projects?: undefined; moreProjects?: undefined }
) & {
  /**
   * The caller's visible agent keys; a picker shows when more than one of the chosen agent's is usable in the
   * picked project. undefined when they could not be loaded: Start then never blocks on a missing key.
   */
  keys?: AgentKey[];
  /** Defaults and ceilings of memory and disk (GET /api/task-limits); without them the inputs only say "default". */
  instance?: Instance;
  /** GET /api/runners (first page): the labels the settings offer. */
  runners?: RunnerPage;
  /** Opens the dialog at once (/tasks?new=1), filled from a task when duplicating (&from=<id>). */
  initial?: { open: true; prefill?: DuplicatePrefill };
};

/** The Start preview button and its dialog: project, then repo, then branch, then template, title and prompt. */
export function StartPreview(props: Props) {
  const fixed = props.project;
  const projects = fixed ? [fixed] : props.projects;
  const prefill = props.initial?.prefill;
  const router = useRouter();
  const pathname = usePathname();
  const dialog = useRef<HTMLDialogElement>(null);
  const latest = useRef("");
  const [repos, setRepos] = useState<RepoOption[] | null>(null);
  const [loadError, setLoadError] = useState("");
  const [templates, setTemplates] = useState<TemplatesState>({ status: "idle" });
  // Shown inside the dialog: a modal <dialog> sits in the top layer, above any toast.
  const [submitError, setSubmitError] = useState("");
  const [loading, startLoading] = useTransition();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const runnerLabels = useMemo(() => usableLabels(props.runners), [props.runners]);
  const form = useForm<Values>({
    // Each field's own checks; onSubmit adds the rules count with the template's (checkSettings).
    resolver: zodResolver(base.extend({ settings: settingsSchema(props.instance) })),
    defaultValues: { project: "", repo: "", ref: "", template: "", title: "", prompt: "", key: "", settings: EMPTY_SETTINGS },
  });
  const { errors, isSubmitting } = form.formState;
  const [picked, repo, ref, template, settings, promptText] = useWatch({ control: form.control, name: ["project", "repo", "ref", "template", "settings", "prompt"] });
  // The Start dialog's settings always name an agent (the built-in default at least).
  const agent = settings.agent || "claude";
  const usable = usableKeys(props.keys ?? [], picked || fixed?.slug, agent);
  // With a prompt the agent starts at once, so it needs a key of its provider (contracts m6 §9).
  const noKey = props.keys !== undefined && promptText.trim() !== "" && usable.length === 0 ? `No ${AGENT_NAME[agent]} key. Add one in Settings → Coding agents.` : "";

  // What the project's default template and the chosen template bring: the base the settings start from.
  const allTemplates = useMemo(() => (templates.status === "ok" ? [...templates.project, ...templates.workspace, ...templates.builtin] : []), [templates]);
  const inherited = useMemo(() => inheritedSettings(templateLayers(allTemplates, template)), [allTemplates, template]);
  const baseRef = useRef<SettingsValues>(EMPTY_SETTINGS);
  const projectDefault = allTemplates.find((t) => t.is_default && t.project !== null);

  /** Moves the settings to a new base: fields the user left alone follow it, changed ones stay. */
  function applyBase(next: SettingsValues, values?: SettingsValues) {
    form.setValue("settings", values ?? rebase(form.getValues("settings"), baseRef.current, next));
    baseRef.current = next;
  }

  // "What will be created": resolve once the inputs rest for RESOLVE_DELAY_MS. Locally invalid settings wait
  // until fixed; the key string makes the effect run only when the request would change.
  const [resolved, setResolved] = useState<ResolveState>({ status: "idle" });
  const resolveSeq = useRef(0);
  const checkSettings = useMemo(() => settingsSchema(props.instance, inherited.rules.map((r) => r.text)), [props.instance, inherited]);
  const settingsOk = checkSettings.safeParse(settings).success;
  const request =
    picked && repo && ref?.trim() && settingsOk && templates.status !== "loading"
      ? JSON.stringify({ project: picked, repo, ref: ref.trim(), template, settings: settingsBody(settings, inherited.base) })
      : "";
  useEffect(() => {
    const seq = ++resolveSeq.current;
    if (!request) return;
    const timer = setTimeout(async () => {
      setResolved({ status: "loading" });
      const res = await resolveTask(JSON.parse(request) as Parameters<typeof resolveTask>[0]);
      if (resolveSeq.current !== seq) return; // a newer change is on its way
      if (res.ok && res.data) {
        form.clearErrors(["settings", "template"]);
        setResolved({ status: "ok", result: res.data });
        return;
      }
      const mapped = mapFieldErrors(res.fieldErrors);
      const placed = mapped.inputs.filter(([p]) => isSettingsPath(p) || p === "template");
      for (const [path, message] of placed) form.setError(path as Path<Values>, { message });
      if (placed.some(([p]) => isSettingsPath(p))) setSettingsOpen(true);
      setResolved({
        status: "error",
        message: placed.length ? "Fix the fields above to see what will be created." : (res.error ?? "Could not check what will be created."),
      });
    }, RESOLVE_DELAY_MS);
    return () => clearTimeout(timer);
  }, [request, form]);

  function pickRepo(repo: RepoOption | undefined, wantRef?: string) {
    form.setValue("repo", repo?.full_name ?? "");
    // Keep a branch the user typed; otherwise follow the repo's default branch.
    if (wantRef) form.setValue("ref", wantRef, { shouldDirty: true });
    else if (!form.getFieldState("ref").isDirty) form.setValue("ref", repo?.default_branch ?? "");
  }

  /** Loads the project's repos and templates; want fills them from a duplicated task. */
  function loadProject(slug: string, want?: DuplicatePrefill) {
    latest.current = slug;
    setRepos(null);
    setLoadError("");
    setTemplates({ status: "idle" });
    form.setValue("template", "");
    applyBase(EMPTY_SETTINGS);
    pickRepo(undefined);
    if (!slug) return;
    setTemplates({ status: "loading" });
    startLoading(async () => {
      const [r, t] = await Promise.all([projectRepos(slug), projectTemplates(slug)]);
      if (latest.current !== slug) return; // the user picked another project meanwhile
      if (!r.ok || !r.data) setLoadError(r.error ?? "Could not load the project's repos.");
      else {
        setRepos(r.data);
        const wanted = want && r.data.find((x) => x.full_name === want.repo);
        pickRepo(wanted ?? r.data[0], wanted ? want.ref : undefined);
      }
      if (!t.ok || !t.data) {
        setTemplates({ status: "error", message: t.error ?? "Could not load the templates." });
        if (want) applyBase(EMPTY_SETTINGS, layerValues(want.layer, EMPTY_SETTINGS));
        return;
      }
      const items = t.data.items;
      const ok = {
        status: "ok" as const,
        project: items.filter((x) => x.project !== null),
        workspace: items.filter((x) => x.project === null),
        builtin: t.data.builtin,
        more: Boolean(t.data.next_cursor),
      };
      setTemplates(ok);
      const all = [...items, ...t.data.builtin];
      const chosen = want?.template && all.some((x) => x.id === want.template) ? want.template : "";
      form.setValue("template", chosen);
      const next = inheritedSettings(templateLayers(all, chosen)).base;
      applyBase(next, want ? layerValues(want.layer, next) : undefined);
    });
  }

  function open() {
    dialog.current?.showModal();
    const first = projects[0];
    if (!form.getValues("project") && first) {
      form.setValue("project", first.slug);
      loadProject(first.slug);
    }
  }

  // /tasks?new=1[&from=<id>]: open once, filled from the task; closing drops the query so a reload does not reopen.
  const opened = useRef(false);
  useEffect(() => {
    if (!props.initial?.open || opened.current) return;
    opened.current = true;
    const el = dialog.current;
    el?.showModal();
    if (prefill && projects.some((p) => p.slug === prefill.project)) {
      form.setValue("project", prefill.project);
      form.setValue("prompt", prefill.prompt);
      if (Object.keys(prefill.layer).length) setSettingsOpen(true);
      loadProject(prefill.project, prefill);
    } else if (projects[0] && !form.getValues("project")) {
      form.setValue("project", projects[0].slug);
      loadProject(projects[0].slug);
    }
    const onClose = () => router.replace(pathname, { scroll: false });
    el?.addEventListener("close", onClose, { once: true });
    return () => el?.removeEventListener("close", onClose);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- runs once when the page asks for the dialog
  }, []);

  function pickTemplate(id: string) {
    form.setValue("template", id);
    form.clearErrors("template");
    applyBase(inheritedSettings(templateLayers(allTemplates, id)).base);
  }

  async function onSubmit(values: Values) {
    setSubmitError("");
    const checked = checkSettings.safeParse(values.settings);
    if (!checked.success) {
      setSettingsOpen(true);
      for (const issue of checked.error.issues) form.setError(["settings", ...issue.path].join(".") as Path<Values>, { message: issue.message });
      return;
    }
    const prompt = values.prompt.trim() ? values.prompt : "";
    // The picker is hidden with one key or none: the API then picks (contracts §4.2 key choice).
    const key = prompt && usable.length > 1 && usable.some((k) => k.id === values.key) ? values.key : "";
    const { settings: s, ...rest } = values;
    const res = await createTask({ ...rest, title: values.title || values.ref, prompt, key, settings: settingsBody(s, inherited.base) });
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
  const option = (t: TaskTemplate) => (
    <option key={t.id} value={t.id}>
      {t.name}
      {t.is_default && t.project ? " (project default)" : ""}
    </option>
  );

  return (
    <>
      <Button onClick={open}>
        <Play aria-hidden />
        Start preview
      </Button>
      <Modal dialogRef={dialog} id="start-preview" title={prefill ? "Duplicate task" : "Start preview"}>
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
            {prefill && !projects.some((p) => p.slug === prefill.project) ? (
              <p className="alert-warning">The task&rsquo;s project is not in this list, so pick one. Its settings were not copied.</p>
            ) : null}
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
                      loadProject(e.target.value);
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
            <Field
              id="sp-template"
              label="Template"
              error={errors.template?.message ?? (templates.status === "error" ? `${templates.message} You can start without one.` : undefined)}
              hint={
                templates.status === "loading"
                  ? "Loading templates…"
                  : projectDefault && template !== projectDefault.id
                    ? `The project default, ${projectDefault.name}, applies first.${templates.status === "ok" && templates.more ? " Showing the first 50 templates." : ""}`
                    : templates.status === "ok" && templates.more
                      ? "Showing the first 50 templates."
                      : "Settings, rules and text around the prompt to start from."
              }
            >
              {(a) => (
                <select
                  {...a}
                  value={template}
                  onChange={(e) => pickTemplate(e.target.value)}
                  disabled={templates.status !== "ok"}
                  className={SELECT}
                >
                  <option value="">No template</option>
                  {templates.status === "ok" ? (
                    <>
                      {templates.project.length ? <optgroup label="This project">{templates.project.map(option)}</optgroup> : null}
                      {templates.workspace.length ? <optgroup label="Workspace">{templates.workspace.map(option)}</optgroup> : null}
                      {templates.builtin.length ? <optgroup label="Built-in">{templates.builtin.map(option)}</optgroup> : null}
                    </>
                  ) : null}
                </select>
              )}
            </Field>
            <Field id="sp-title" label="Title" hint="Optional. Defaults to the branch." error={errors.title?.message}>
              {(a) => <Input {...a} {...form.register("title")} placeholder="Checkout redesign…" autoComplete="off" />}
            </Field>
            <Field
              id="sp-prompt"
              label={`What should ${AGENT_NAME[agent]} do?`}
              hint={
                settings.prompt_before || settings.prompt_after
                  ? "Optional. The text before and after the prompt from Settings is added around it."
                  : `Optional. ${AGENT_NAME[agent]} starts on it once the preview runs, and you follow along on the task page. Settings choose the agent.`
              }
              error={errors.prompt?.message}
            >
              {(a) => <Textarea {...a} {...form.register("prompt")} rows={3} placeholder="Make the checkout button green…" className="resize-y text-base sm:text-sm" />}
            </Field>
            {usable.length > 1 ? (
              <Field id="sp-key" label={`${PROVIDER_LABEL[agent]} API key`} hint="Used for this task's messages." error={errors.key?.message}>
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
            <SettingsSection
              form={form}
              instance={props.instance}
              open={settingsOpen}
              onOpenChange={setSettingsOpen}
              base={inherited.base}
              inheritedRules={inherited.rules}
              runnerLabels={runnerLabels}
            />
            <WhatWillBeCreated state={request ? resolved : { status: "idle" }} />
            {submitError ? (
              <p role="alert" className="alert-error break-words">
                {submitError}
              </p>
            ) : null}
            {noKey ? (
              <p id="sp-no-key" className="alert-warning break-words">
                <span>
                  No {AGENT_NAME[agent]} key. Add one in <Link href="/settings/coding-agents">Settings → Coding agents</Link>.
                </span>
              </p>
            ) : null}
            <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
              <Button type="button" variant="outline" onClick={() => dialog.current?.close()}>
                Cancel
              </Button>
              <Button
                type="submit"
                disabled={isSubmitting || loading || !repos?.length || Boolean(noKey)}
                title={noKey || undefined}
                aria-describedby={noKey ? "sp-no-key" : undefined}
              >
                {isSubmitting ? "Starting preview…" : "Start preview"}
              </Button>
            </div>
          </form>
        )}
      </Modal>
    </>
  );
}
