"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@/shared/ui/button";
import { Field } from "@/shared/ui/field";
import { Input } from "@/shared/ui/input";
import { REPO_PATTERN } from "@/lib/validation";
import { addRepo } from "../../actions";

const schema = z.object({ repo: z.string().trim().regex(REPO_PATTERN, "Write the repo as owner/name, e.g. acme/checkout-api.") });

export function AddRepoForm({ slug }: { slug: string }) {
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), defaultValues: { repo: "" } });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit({ repo }: { repo: string }) {
    const res = await addRepo(slug, repo);
    if (!res.ok) {
      form.setError("repo", { message: res.fieldErrors?.repo ?? res.error ?? "Could not add the repo." }, { shouldFocus: true });
      return;
    }
    form.reset();
    toast.success(`Added ${repo}. Sync to fetch its history.`);
  }

  return (
    <form noValidate onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-2">
      <Field id="add-repo" label="Add a repo" error={errors.repo?.message}>
        {(a) => (
          <div className="flex gap-2">
            <Input {...a} {...form.register("repo")} placeholder="owner/name…" autoComplete="off" autoCapitalize="none" spellCheck={false} className="font-mono" />
            <Button type="submit" variant="outline" disabled={isSubmitting}>
              {isSubmitting ? "Adding…" : "Add"}
            </Button>
          </div>
        )}
      </Field>
    </form>
  );
}
