import type { Metadata } from "next";
import Link from "next/link";
import { FilterX, LayoutTemplate } from "lucide-react";
import { apiGet, apiTry } from "@nayanjaiswal1/kit/api/server";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { EmptyState } from "@nayanjaiswal1/kit/ui/empty-state";
import { PageHeader } from "@nayanjaiswal1/kit/ui/page-header";
import { DeleteButton } from "@/components/delete-button";
import { Pagination } from "@/components/pagination";
import { RelativeTime } from "@/components/relative-time";
import { SelectField } from "@/components/select-field";
import type { Page, ProjectSummary, RunnerPage, TaskLimitsView, TaskSettingsLayer, TaskTemplate, TaskTemplatePage } from "@/lib/types";
import { SLUG_PATTERN } from "@/lib/validation";
import { activeWorkspace, canManage } from "@/lib/workspace";
import { AGENT_LABEL, DATA_LABEL, formatMiB, formatMinutes, TYPE_LABEL } from "../../tasks/labels";
import { deleteTemplate } from "./actions";
import { DefaultButton, TemplateDialog } from "./template-dialog";

export const metadata: Metadata = { title: "Templates" };

/** A short line of what a layer sets: "UI only · 2 rules · labels gpu". */
function summary(s: TaskSettingsLayer): string {
  const parts: string[] = [];
  if (s.type) parts.push(TYPE_LABEL[s.type]);
  for (const [k, v] of Object.entries(s.data ?? {})) if (v) parts.push(`${k} ${DATA_LABEL[v].toLowerCase()}`);
  if (s.memory_mib) parts.push(`${formatMiB(s.memory_mib)} memory`);
  if (s.disk_mib) parts.push(`${formatMiB(s.disk_mib)} disk`);
  if (s.idle_minutes) parts.push(`sleeps after ${formatMinutes(s.idle_minutes)}`);
  if (s.agent) parts.push(AGENT_LABEL[s.agent] ?? s.agent);
  if (s.model) parts.push(s.model);
  const rules = s.rules?.length ?? 0;
  if (rules) parts.push(rules === 1 ? "1 rule" : `${rules} rules`);
  if (s.prompt_before || s.prompt_after) parts.push("text around the prompt");
  const env = Object.keys(s.env ?? {}).length;
  if (env) parts.push(env === 1 ? "1 env value" : `${env} env values`);
  if (s.labels) parts.push(s.labels.length ? `labels ${s.labels.join(", ")}` : "any runner");
  return parts.length ? parts.join(" · ") : "Sets nothing";
}

export default async function TemplatesPage({ searchParams }: { searchParams: Promise<{ project?: string; cursor?: string }> }) {
  const sp = await searchParams;
  const project = sp.project && SLUG_PATTERN.test(sp.project) ? sp.project : "";
  const query = new URLSearchParams();
  if (project) query.set("project", project);
  if (sp.cursor) query.set("cursor", sp.cursor);
  // Limits and runners only fill hints and label chips in the dialog; a failure hides them.
  const [page, projects, ws, limits, runners] = await Promise.all([
    apiTry<TaskTemplatePage>(`/api/task-templates${query.size ? `?${query}` : ""}`),
    apiGet<Page<ProjectSummary>>("/api/projects"),
    activeWorkspace(),
    apiTry<TaskLimitsView>("/api/task-limits"),
    apiTry<RunnerPage>("/api/runners"),
  ]);
  const manage = canManage(ws);
  const projectList = projects.items.map((p) => ({ slug: p.slug, name: p.name }));
  const runnerLabels = [...new Set((runners.data?.items ?? []).flatMap((r) => r.labels ?? []))].sort();
  const dialog = { projects: projectList, manage, instance: limits.data?.instance, runnerLabels };
  const items = page.data?.items ?? [];
  const builtin = page.data?.builtin ?? [];
  const empty = items.length === 0 && !sp.cursor;

  const header = (
    <PageHeader
      title="Templates"
      description="Starting points for new tasks: settings, rules for the agent and text around the prompt. A project's default applies to every new task of it."
    >
      {projectList.length || manage ? <TemplateDialog mode="create" {...dialog} /> : null}
    </PageHeader>
  );

  if (!page.ok) {
    return (
      <>
        {header}
        <p role="alert" className="alert-error">
          {page.status === 422 ? "That project is not one you can see. Pick another." : (page.error ?? "Could not load the templates. Try again.")}{" "}
          <Link href="/settings/templates">Show all templates</Link>
        </p>
      </>
    );
  }

  const row = (t: TaskTemplate) => (
    <tr key={t.id}>
      <td className="min-w-0">
        <span className="flex min-w-0 flex-col gap-0.5">
          <span className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="truncate font-medium">{t.name}</span>
            {t.is_default ? <span className="chip chip-primary">Project default</span> : null}
          </span>
          {t.description ? <span className="break-words text-sm text-muted-foreground">{t.description}</span> : null}
          <span className="break-words text-xs text-muted-foreground">{summary(t.settings ?? {})}</span>
        </span>
      </td>
      <td data-label="Used in">{t.project ? t.project.name : <span className="text-muted-foreground">Every project</span>}</td>
      <td data-label="Changed" className="text-muted-foreground">
        <RelativeTime iso={t.updated_at} />
        {t.created_by ? <span className="block text-xs">by @{t.created_by.login}</span> : null}
      </td>
      <td className="text-right">
        <span className="inline-flex flex-wrap justify-end gap-2">
          {t.can_edit ? <TemplateDialog mode="edit" template={t} {...dialog} /> : null}
          {manage && t.project ? <DefaultButton template={t} /> : null}
          {t.can_edit ? (
            <DeleteButton
              label="Delete"
              confirm={`Delete the template ${t.name}? Tasks made from it keep its name. This cannot be undone.`}
              done={`Deleted ${t.name}`}
              run={deleteTemplate.bind(null, t.id)}
            />
          ) : null}
        </span>
      </td>
    </tr>
  );

  return (
    <>
      {header}
      <form method="get" aria-label="Filter templates" className="card-base mb-4 flex flex-wrap items-end gap-3 p-4">
        <SelectField
          name="project"
          label="Project"
          value={project}
          options={[{ value: "", label: "Every project" }, ...projectList.map((p) => ({ value: p.slug, label: p.name }))]}
        />
        <div className="flex w-full gap-2 sm:w-auto">
          <Button type="submit" variant="outline" className="flex-1 sm:flex-none">
            Filter
          </Button>
          {project ? (
            <Button asChild variant="ghost" className="flex-1 sm:flex-none">
              <Link href="/settings/templates" className="hover:no-underline">
                <FilterX aria-hidden />
                Clear
              </Link>
            </Button>
          ) : null}
        </div>
      </form>

      <section aria-labelledby="templates" className="card-base min-w-0 overflow-hidden">
        <div className="card-header">
          <h2 id="templates">{project ? "Workspace and project templates" : "Your workspace's templates"}</h2>
        </div>
        {empty ? (
          <EmptyState
            icon={<LayoutTemplate />}
            title={project ? "No templates for this project yet" : "No templates yet"}
            action={projectList.length || manage ? <TemplateDialog mode="create" {...dialog} /> : undefined}
          >
            Make one for the kinds of task you start often, or copy a built-in one below.
          </EmptyState>
        ) : items.length === 0 ? (
          <p className="px-4 py-6 text-sm text-muted-foreground">No more templates.</p>
        ) : (
          <div className="table-cards">
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">Template</th>
                  <th scope="col">Used in</th>
                  <th scope="col">Changed</th>
                  <th scope="col">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>{items.map(row)}</tbody>
            </table>
          </div>
        )}
      </section>
      <Pagination basePath={project ? `/settings/templates?project=${project}` : "/settings/templates"} cursor={sp.cursor} next={page.data?.next_cursor ?? ""} />

      {builtin.length ? (
        <section aria-labelledby="builtin" className="card-base mt-6 min-w-0 overflow-hidden">
          <div className="card-header">
            <h2 id="builtin">Built-in</h2>
            <span className="text-sm text-muted-foreground">Read-only</span>
          </div>
          <ul className="divide-y divide-border">
            {builtin.map((t) => (
              <li key={t.id} className="flex flex-col gap-2 px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
                <span className="flex min-w-0 flex-col gap-0.5">
                  <span className="font-medium">{t.name}</span>
                  {t.description ? <span className="text-sm text-muted-foreground">{t.description}</span> : null}
                  <span className="break-words text-xs text-muted-foreground">{summary(t.settings ?? {})}</span>
                </span>
                {projectList.length || manage ? (
                  <span className="shrink-0">
                    <TemplateDialog mode="copy" template={t} {...dialog} />
                  </span>
                ) : null}
              </li>
            ))}
          </ul>
        </section>
      ) : null}
    </>
  );
}
