"use client";

import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { toast } from "sonner";
import { z } from "zod";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import { Field } from "@nayanjaiswal1/kit/ui/field";
import { Input } from "@nayanjaiswal1/kit/ui/input";
import { Textarea } from "@nayanjaiswal1/kit/ui/textarea";
import type { QaSettings } from "@/lib/types";
import { saveQaSettings } from "../../../actions";

const schema = z.object({
  target_url: z.url({ protocol: /^https?$/, error: "Enter the full address, starting with https://." }).max(500),
  notes: z.string().max(20000, "Keep notes under 20,000 characters."),
  login_username: z.string().trim().max(200),
  login_password: z.string().max(200),
});
type Values = z.infer<typeof schema>;

export function SettingsForm({ slug, settings }: { slug: string; settings: QaSettings }) {
  const form = useForm<Values>({
    resolver: zodResolver(schema),
    defaultValues: { target_url: settings.target_url, notes: settings.notes, login_username: settings.login_username, login_password: "" },
  });
  const { errors, isSubmitting } = form.formState;

  async function onSubmit(v: Values) {
    // An empty password field keeps the saved one; removing the username clears the password too.
    const password = v.login_username === "" ? "" : v.login_password === "" ? null : v.login_password;
    const res = await saveQaSettings(slug, { ...v, login_password: password });
    if (!res.ok) {
      for (const [k, msg] of Object.entries(res.fieldErrors ?? {})) form.setError(k as keyof Values, { message: msg });
      if (!res.fieldErrors) toast.error(res.error ?? "Could not save the settings.");
      return;
    }
    form.setValue("login_password", "");
    toast.success("Test settings saved");
  }

  return (
    <section aria-labelledby="qa-settings" className="card-base h-fit">
      <div className="card-header">
        <h2 id="qa-settings">Site under test</h2>
      </div>
      <form onSubmit={form.handleSubmit(onSubmit)} className="flex flex-col gap-4 p-4" noValidate>
        <Field id="target-url" label="Site URL" hint="Where the agent starts every test." error={errors.target_url?.message}>
          {(a) => <Input {...a} {...form.register("target_url")} type="url" inputMode="url" placeholder="https://staging.example.com" autoComplete="off" />}
        </Field>
        <Field id="notes" label="Product notes" hint="What the app does, key flows, what must never break. Optional." error={errors.notes?.message}>
          {(a) => <Textarea {...a} {...form.register("notes")} rows={4} placeholder="Shop for running gear. Checkout must work for guests…" />}
        </Field>
        <Field id="login-username" label="Test account" hint="Use a dedicated test user, never a real one." error={errors.login_username?.message}>
          {(a) => <Input {...a} {...form.register("login_username")} placeholder="Email or username" autoComplete="off" />}
        </Field>
        <Field
          id="login-password"
          label="Test password"
          hint={settings.has_password ? "Saved. Leave empty to keep it." : "Stored encrypted. Claude never sees it."}
          error={errors.login_password?.message}
        >
          {(a) => <Input {...a} {...form.register("login_password")} type="password" autoComplete="new-password" placeholder={settings.has_password ? "••••••••" : ""} />}
        </Field>
        <Button type="submit" disabled={isSubmitting} className="self-start">
          {isSubmitting ? "Saving…" : "Save"}
        </Button>
      </form>
    </section>
  );
}
