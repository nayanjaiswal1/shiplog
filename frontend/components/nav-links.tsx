"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { Bot, FlaskConical, FolderGit2, Gauge, LayoutTemplate, ListChecks, PlugZap, Rocket, Users } from "lucide-react";
import { cn } from "@nayanjaiswal1/kit/lib/utils";

const LINKS = [
  { href: "/projects", label: "Projects", icon: FolderGit2 },
  { href: "/tasks", label: "Tasks", icon: Rocket },
  { href: "/get-started", label: "Get started", icon: ListChecks },
  { href: "/settings/templates", label: "Templates", icon: LayoutTemplate },
  // The m2 and m3 contracts place these "after Runners"; Runners has no nav entry (it is reached from Tasks), so they follow Tasks (and Templates, m4 §8).
  { href: "/settings/limits", label: "Task limits", icon: Gauge },
  { href: "/settings/coding-agents", label: "Coding agents", icon: Bot },
  { href: "/agent", label: "Browser agent", icon: Bot },
  { href: "/settings/ai", label: "AI testing", icon: FlaskConical },
  { href: "/settings/mcp", label: "MCP access", icon: PlugZap },
  { href: "/workspace", label: "Members", icon: Users },
];

/** Main navigation: a vertical list in the sidebar, a row in the mobile top bar. */
export function NavLinks({ layout }: { layout: "sidebar" | "bar" }) {
  const pathname = usePathname();
  return (
    <nav aria-label="Main" className={layout === "sidebar" ? "flex flex-col gap-0.5" : "flex gap-1"}>
      {LINKS.map(({ href, label, icon: Icon }) => {
        const active = pathname === href || pathname.startsWith(`${href}/`);
        return (
          <Link
            key={href}
            href={href}
            aria-current={active ? "page" : undefined}
            className={cn(
              "flex min-h-11 items-center gap-2.5 rounded-md px-3 text-sm font-medium transition-colors hover:no-underline lg:min-h-9",
              active ? "bg-primary/10 text-primary" : "text-muted-foreground hover:bg-accent hover:text-foreground",
            )}
          >
            <Icon aria-hidden className="size-4" />
            {label}
          </Link>
        );
      })}
    </nav>
  );
}
