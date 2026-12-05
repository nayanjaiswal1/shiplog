"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { createWorkspace } from "../actions";

const schema = z.object({ name: z.string().trim().min(1, "Name the workspace.").max(100, "Keep it under 100 characters.") });

/** A team workspace without the GitHub App: members sync with their own GitHub access. */
export function CreateWorkspaceForm() {
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), defaultValues: { name: "" } });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit({ name }: { name: string }) {
    const res = await createWorkspace(name);
    if (res.fieldErrors?.name) form.setError("name", { message: res.fieldErrors.name });
    else if (res.error) toast.error(res.error);
  }

  return (
    <section aria-labelledby="new-workspace" className="card-base h-fit">
      <div className="card-header">
        <h2 id="new-workspace">New team workspace</h2>
      </div>
      <form onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-4 p-4" noValidate>
        <Field id="workspace-name" label="Name" hint="You become its owner and can invite people by GitHub username." error={errors.name?.message}>
          {(a) => <Input {...a} {...form.register("name")} placeholder="Platform team…" autoComplete="off" />}
        </Field>
        <Button type="submit" disabled={isSubmitting}>
          {isSubmitting ? "Creating workspace…" : "Create workspace"}
        </Button>
      </form>
    </section>
  );
}
