"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { Controller, useForm, useWatch } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Segmented } from "@nayanjaiswal1/kit/ui/segmented";
import { inviteMember } from "../actions";

// GitHub usernames: letters, digits and single hyphens, at most 39 characters.
const LOGIN = /^[A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){0,38}$/;

const schema = z.object({
  login: z
    .string()
    .trim()
    .transform((s) => s.replace(/^@/, ""))
    .pipe(z.string().regex(LOGIN, "Enter a GitHub username, e.g. octocat.")),
  role: z.enum(["member", "admin"]),
});

type FormIn = z.input<typeof schema>;
type FormOut = z.output<typeof schema>;

const ROLES = [
  { value: "member", label: "Member" },
  { value: "admin", label: "Admin" },
] as const;

export function InviteForm({ full }: { full: boolean }) {
  const form = useForm<FormIn, unknown, FormOut>({ resolver: zodResolver(schema), defaultValues: { login: "", role: "member" } });
  const { errors, isSubmitting } = form.formState;
  const role = useWatch({ control: form.control, name: "role" });

  async function onSubmit(values: FormOut) {
    const res = await inviteMember(values);
    if (res.ok) {
      toast.success(`Invited @${values.login}`);
      form.reset({ login: "", role: values.role });
      return;
    }
    if (res.fieldErrors?.login) form.setError("login", { message: res.fieldErrors.login });
    else toast.error(res.error ?? "Could not send the invitation.");
  }

  return (
    <section aria-labelledby="invite" className="card-base h-fit">
      <div className="card-header">
        <h2 id="invite">Invite a teammate</h2>
      </div>
      <form onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-4 p-4" noValidate>
        <Field id="invite-login" label="GitHub username" hint="They join after signing in to shiplog with that GitHub account." error={errors.login?.message}>
          {(a) => <Input {...a} {...form.register("login")} placeholder="octocat…" autoComplete="off" autoCapitalize="none" spellCheck={false} />}
        </Field>
        <div className="flex flex-col gap-1.5">
          <span className="text-sm font-medium">Role</span>
          <Controller
            control={form.control}
            name="role"
            render={({ field }) => <Segmented ariaLabel="Role" options={ROLES} value={field.value} onChange={field.onChange} showLabels className="self-start" />}
          />
          <p className="text-xs text-muted-foreground">
            {role === "admin" ? "Admins add projects and repos, and manage people." : "Members view, compare and sync the projects they can read on GitHub."}
          </p>
        </div>
        <Button type="submit" disabled={isSubmitting || full}>
          {isSubmitting ? "Sending invitation…" : "Send invitation"}
        </Button>
        {full ? <p className="text-sm text-muted-foreground">This workspace is at its member limit. Remove someone or cancel an invitation first.</p> : null}
      </form>
    </section>
  );
}
