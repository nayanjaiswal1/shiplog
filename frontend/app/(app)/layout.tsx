import Link from "next/link";
import { cookies } from "next/headers";
import { LogOut } from "lucide-react";
import { Logo } from "@/components/logo";
import { NavLinks } from "@/components/nav-links";
import { apiGet } from "@nayanjaiswal1/kit/api/server";
import { THEME_COOKIE, parseTheme } from "@nayanjaiswal1/kit/theme/theme";
import { ThemeSwitcher } from "@nayanjaiswal1/kit/theme/theme-switcher";
import { Button } from "@nayanjaiswal1/kit/ui/button";
import type { User } from "@/lib/types";
import { getWorkspaces } from "@/lib/workspace";
import { signOut } from "./actions";
import { WorkspaceSwitcher } from "./workspace-switcher";

function SignOutButton() {
  return (
    <form action={signOut}>
      <Button type="submit" variant="ghost" size="icon" aria-label="Sign out" title="Sign out">
        <LogOut aria-hidden />
      </Button>
    </form>
  );
}

export default async function AppLayout({ children }: { children: React.ReactNode }) {
  const [me, workspaces, store] = await Promise.all([apiGet<User>("/api/me"), getWorkspaces(), cookies()]);
  const theme = parseTheme(store.get(THEME_COOKIE)?.value);

  return (
    <div className="min-h-dvh lg:grid lg:grid-cols-[15rem_minmax(0,1fr)]">
      <a href="#main" className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-3 focus:z-toast focus:rounded-md focus:bg-card focus:px-3 focus:py-2">
        Skip to content
      </a>

      {/* Sidebar, lg and up */}
      <aside className="sticky top-0 hidden h-dvh flex-col gap-6 border-r border-sidebar-border bg-sidebar px-3 py-5 lg:flex">
        <Link href="/projects" aria-label="shiplog, projects" className="px-3 hover:no-underline">
          <Logo />
        </Link>
        <WorkspaceSwitcher items={workspaces.items} invites={workspaces.invites.length} />
        <NavLinks layout="sidebar" />
        <div className="mt-auto flex flex-col gap-4 px-1">
          <ThemeSwitcher initial={theme} />
          <div className="flex items-center gap-2 border-t border-sidebar-border pt-4">
            {/* eslint-disable-next-line nextjs/no-img-element -- 28px GitHub avatar; next/image adds nothing here */}
            <img src={me.avatar_url} alt="" width={28} height={28} className="size-7 rounded-full" />
            <span className="flex min-w-0 flex-col">
              <span className="truncate text-sm font-medium">{me.name || me.login}</span>
              <span className="truncate text-xs text-muted-foreground">@{me.login}</span>
            </span>
            <span className="ml-auto">
              <SignOutButton />
            </span>
          </div>
        </div>
      </aside>

      {/* Top bar, below lg */}
      <header className="sticky top-0 z-sticky border-b border-border bg-background/95 backdrop-blur lg:hidden">
        <div className="flex h-14 items-center gap-2 px-4">
          <Link href="/projects" aria-label="shiplog, projects" className="hover:no-underline">
            <Logo />
          </Link>
          <WorkspaceSwitcher items={workspaces.items} invites={workspaces.invites.length} compact />
          <div className="ml-auto flex items-center gap-1">
            <ThemeSwitcher initial={theme} />
            <SignOutButton />
          </div>
        </div>
        <div className="overflow-x-auto px-2 pb-1">
          <NavLinks layout="bar" />
        </div>
      </header>

      <main id="main" tabIndex={-1} className="min-w-0 px-4 pt-6 pb-16 sm:px-8 lg:px-10 lg:pt-10">
        <div className="mx-auto max-w-6xl">{children}</div>
      </main>
    </div>
  );
}
