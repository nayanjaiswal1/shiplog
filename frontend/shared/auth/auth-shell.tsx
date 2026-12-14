import type * as React from "react";

/**
 * Split sign-in layout (adapted from MindForge's AuthPageShell): the product's
 * brand panel on the left from lg up, the form column on the right. Below lg
 * only the form column shows, with the brand mark on top.
 */
export function AuthPageShell({
  brand,
  panel,
  title,
  description,
  children,
  footer,
}: {
  /** Small brand mark, shown on top of the form column below lg. */
  brand: React.ReactNode;
  /** Brand panel content (lg and up). */
  panel: React.ReactNode;
  title: string;
  description?: React.ReactNode;
  children: React.ReactNode;
  footer?: React.ReactNode;
}) {
  return (
    <main className="grid min-h-dvh lg:h-dvh lg:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)] lg:overflow-hidden">
      <aside className="relative hidden flex-col justify-between overflow-hidden border-r border-sidebar-border bg-sidebar p-12 lg:flex">
        {panel}
      </aside>
      <section className="flex min-h-dvh flex-col gap-10 px-6 py-8 sm:px-10 lg:min-h-0 lg:overflow-y-auto lg:px-16">
        <header className="lg:invisible">{brand}</header>
        <div className="m-auto flex w-full max-w-sm flex-col gap-8">
          <div className="flex flex-col gap-2">
            <h1>{title}</h1>
            {description ? <p className="text-muted-foreground">{description}</p> : null}
          </div>
          {children}
        </div>
        {footer ? <footer className="text-xs text-muted-foreground">{footer}</footer> : null}
      </section>
    </main>
  );
}
