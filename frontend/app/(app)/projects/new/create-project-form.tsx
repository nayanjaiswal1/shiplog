"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@/shared/ui/button";
import { Card } from "@/shared/ui/card";
import { Field } from "@/shared/ui/field";
import { Input } from "@/shared/ui/input";
import { Textarea } from "@/shared/ui/textarea";
import { REPO_PATTERN, SLUG_PATTERN } from "@/lib/validation";
import { createProject } from "../../actions";

const schema = z.object({
  name: z.string().trim().min(1, "Enter a name.").max(100, "Keep the name under 100 characters."),
  slug: z.string().trim().regex(SLUG_PATTERN, "Use lowercase letters, digits and dashes, starting with a letter or digit."),
  repos: z
    .string()
    .trim()
    .refine((v) => v === "" || v.split(/[\s,]+/).every((r) => REPO_PATTERN.test(r)), "Write each repo as owner/name, one per line."),
});
type Values = z.infer<typeof schema>;

function slugify(name: string): string {
  return name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 63);
}

export function CreateProjectForm() {
  const form = useForm<Values>({ resolver: zodResolver(schema), defaultValues: { name: "", slug: "", repos: "" }, shouldFocusError: true });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit(v: Values) {
    const repos = v.repos ? v.repos.split(/[\s,]+/) : [];
    const res = await createProject({ name: v.name, slug: v.slug, repos });
    if (res?.fieldErrors) {
      for (const [k, msg] of Object.entries(res.fieldErrors)) {
        if (k === "name" || k === "slug" || k === "repos") form.setError(k, { message: msg }, { shouldFocus: true });
      }
    }
    if (res?.error) toast.error(res.error);
  }

  return (
    <Card as="section" aria-label="Create a project" className="p-5 sm:p-6">
      <form onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-5" noValidate>
        <div className="grid gap-5 sm:grid-cols-2">
          <Field id="name" label="Name" error={errors.name?.message}>
            {(a) => (
              <Input
                {...a}
                {...form.register("name", {
                  onChange: (e: React.ChangeEvent<HTMLInputElement>) => {
                    if (!form.getFieldState("slug").isDirty) form.setValue("slug", slugify(e.target.value));
                  },
                })}
                placeholder="Checkout…"
                autoComplete="off"
              />
            )}
          </Field>
          <Field id="slug" label="Slug" hint="Used in URLs and by MCP tools." error={errors.slug?.message}>
            {(a) => <Input {...a} {...form.register("slug")} placeholder="checkout…" autoComplete="off" autoCapitalize="none" spellCheck={false} className="font-mono" />}
          </Field>
        </div>
        <Field id="repos" label="Repos" hint="owner/name, one per line. You can add more later." error={errors.repos?.message}>
          {(a) => (
            <Textarea
              {...a}
              {...form.register("repos")}
              rows={3}
              placeholder={"acme/checkout-api\nacme/checkout-web…"}
              autoCapitalize="none"
              spellCheck={false}
              className="font-mono"
            />
          )}
        </Field>
        <div className="flex justify-end">
          <Button type="submit" disabled={isSubmitting}>
            {isSubmitting ? "Creating project…" : "Create project"}
          </Button>
        </div>
      </form>
    </Card>
  );
}
