"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { Copy, Pencil, Plus, Star, StarOff } from "lucide-react";
import { useMemo, useRef, useState, useTransition } from "react";
import { useForm, useWatch, type Path } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Textarea } from "@nayanjaiswal1/kit/ui/textarea";
import { Modal } from "@/components/modal";
import type { TaskTemplate } from "@/lib/types";
import { isSettingsPath, layerValues, mapFieldErrors, NO_OPINION, settingsBody, settingsSchema, START_PATHS, type Instance, type SettingsValues } from "../../tasks/settings-form";
import { SELECT, SettingsSection } from "../../tasks/task-settings";
import { createTemplate, updateTemplate } from "./actions";

const fields = z.object({
  name: z.string().trim().min(1, "Name the template.").max(100, "Keep it under 100 characters."),
  description: z.string().trim().max(500, "Keep it under 500 characters."),
  project: z.string(),
  is_default: z.boolean(),
});
type Values = z.infer<typeof fields> & { settings: SettingsValues };

const PATHS = ["name", "description", "project", "is_default", ...START_PATHS.filter(isSettingsPath)] as const;

type Props = {
  projects: { slug: string; name: string }[];
  /** Owners and admins: workspace templates and the project default. */
  manage: boolean;
  instance?: Instance;
  runnerLabels: string[];
} & (
  | { mode: "create"; template?: undefined }
  /** Copy of a built-in: create, filled from it. */
  | { mode: "copy"; template: TaskTemplate }
  | { mode: "edit"; template: TaskTemplate }
);

/** Create, copy or edit a template; the settings are the Start dialog's, and a field left empty is not set. */
export function TemplateDialog(props: Props) {
  const { template, mode } = props;
  const dialog = useRef<HTMLDialogElement>(null);
  const [settingsOpen, setSettingsOpen] = useState(mode !== "create");
  const [formError, setFormError] = useState("");
  const initial = (): Values => ({
    name: mode === "copy" ? `${template.name} copy` : (template?.name ?? ""),
    description: template?.description ?? "",
    project: template?.project?.slug ?? (props.manage ? "" : (props.projects[0]?.slug ?? "")),
    is_default: mode === "edit" ? template.is_default : false,
    settings: template ? layerValues(template.settings) : NO_OPINION,
  });
  const checkSettings = useMemo(() => settingsSchema(props.instance), [props.instance]);
  const form = useForm<Values>({ resolver: zodResolver(fields.extend({ settings: checkSettings })), defaultValues: initial() });
  const { errors, isSubmitting } = form.formState;
  const project = useWatch({ control: form.control, name: "project" });

  function open() {
    form.reset(initial());
    setFormError("");
    dialog.current?.showModal();
  }

  async function onSubmit(v: Values, e?: React.BaseSyntheticEvent) {
    // The form's own dialog, so the submit handler does not read the ref (it runs from render-time handleSubmit).
    const own = (e?.target as HTMLElement | undefined)?.closest("dialog");
    setFormError("");
    const settings = settingsBody(v.settings, NO_OPINION) ?? {};
    const res =
      mode === "edit"
        ? await updateTemplate(template.id, {
            name: v.name,
            description: v.description,
            settings,
            // Only owners and admins may set or clear the default (contracts m4 §3.1).
            ...(props.manage && template.project ? { is_default: v.is_default } : {}),
          })
        : await createTemplate({ name: v.name, description: v.description, project: v.project, settings, is_default: props.manage && Boolean(v.project) && v.is_default });
    if (res.ok) {
      toast.success(mode === "edit" ? `Saved ${v.name.trim()}` : `Created ${v.name.trim()}`);
      own?.close();
      return;
    }
    const mapped = mapFieldErrors(res.fieldErrors, PATHS);
    if (mapped.inputs.some(([p]) => isSettingsPath(p))) setSettingsOpen(true);
    mapped.inputs.forEach(([path, message], i) => form.setError(path as Path<Values>, { message }, { shouldFocus: i === 0 }));
    if (!mapped.inputs.length || mapped.other.length) setFormError(mapped.other.join(" ") || res.error || "Could not save the template.");
  }

  const id = `tpl-${mode}-${template?.id ?? "new"}`;
  const projectLocked = mode === "edit";
  const title = mode === "edit" ? `Edit ${template.name}` : mode === "copy" ? `Copy ${template.name}` : "New template";

  return (
    <>
      {mode === "create" ? (
        <Button onClick={open}>
          <Plus aria-hidden />
          New template
        </Button>
      ) : (
        <Button variant="outline" size="sm" onClick={open}>
          {mode === "copy" ? <Copy aria-hidden /> : <Pencil aria-hidden />}
          {mode === "copy" ? "Copy" : "Edit"}
        </Button>
      )}
      <Modal dialogRef={dialog} id={id} title={title}>
        <form noValidate onSubmit={form.handleSubmit(onSubmit, (e) => e.settings && setSettingsOpen(true))} className="flex flex-col gap-4 p-4 text-left">
          <Field id={`${id}-name`} label="Name" error={errors.name?.message}>
            {(a) => <Input {...a} {...form.register("name")} placeholder="UI change…" autoComplete="off" />}
          </Field>
          <Field id={`${id}-description`} label="Description" hint="Optional. Shown when someone picks a template." error={errors.description?.message}>
            {(a) => <Textarea {...a} {...form.register("description")} rows={2} className="resize-y text-base sm:text-sm" />}
          </Field>
          {projectLocked ? (
            <p className="flex min-w-0 flex-col gap-1 text-sm">
              <span className="font-medium">Used in</span>
              <span className="truncate text-muted-foreground">{template.project ? template.project.name : "Every project of the workspace"}</span>
            </p>
          ) : (
            <Field
              id={`${id}-project`}
              label="Used in"
              hint={props.manage ? "A workspace template is offered in every project." : "Owners and admins make workspace templates."}
              error={errors.project?.message}
            >
              {(a) => (
                <select {...a} {...form.register("project")} className={SELECT}>
                  {props.manage ? <option value="">Every project (workspace)</option> : null}
                  {props.projects.map((p) => (
                    <option key={p.slug} value={p.slug}>
                      {p.name}
                    </option>
                  ))}
                </select>
              )}
            </Field>
          )}
          {props.manage && (projectLocked ? template.project : project) ? (
            <label className="flex min-h-11 cursor-pointer items-start gap-3 text-sm">
              <input type="checkbox" {...form.register("is_default")} className="mt-0.5 size-5 shrink-0 accent-primary" />
              <span className="flex flex-col gap-0.5">
                <span className="font-medium">The project&rsquo;s default</span>
                <span className="text-muted-foreground">Applied to every new task of the project first, under any template picked. It replaces the current default.</span>
                {errors.is_default?.message ? (
                  <span role="alert" className="text-destructive">
                    {errors.is_default.message}
                  </span>
                ) : null}
              </span>
            </label>
          ) : null}
          <SettingsSection form={form} instance={props.instance} open={settingsOpen} onOpenChange={setSettingsOpen} mode="layer" runnerLabels={props.runnerLabels} />
          <p className="text-sm text-muted-foreground">
            Every member who can see the template sees its environment values. Put secrets in the project&rsquo;s secrets instead.
          </p>
          {formError ? (
            <p role="alert" className="alert-error break-words">
              {formError}
            </p>
          ) : null}
          <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
            <Button type="button" variant="outline" onClick={() => dialog.current?.close()}>
              Cancel
            </Button>
            <Button type="submit" disabled={isSubmitting}>
              {isSubmitting ? "Saving…" : mode === "edit" ? "Save template" : "Create template"}
            </Button>
          </div>
        </form>
      </Modal>
    </>
  );
}

/** Make a project template the default, or clear it (owners and admins). */
export function DefaultButton({ template }: { template: TaskTemplate }) {
  const [pending, start] = useTransition();
  const next = !template.is_default;
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={pending}
      onClick={() =>
        start(async () => {
          const res = await updateTemplate(template.id, { is_default: next });
          if (res.ok) toast.success(next ? `${template.name} is now the project's default` : `${template.name} is no longer the default`);
          else toast.error(res.error ?? "Could not change the default.");
        })
      }
    >
      {next ? <Star aria-hidden /> : <StarOff aria-hidden />}
      {pending ? "Saving…" : next ? "Make default" : "Clear default"}
    </Button>
  );
}
