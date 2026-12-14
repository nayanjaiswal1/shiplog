"use client";

import { Monitor, Moon, Sun } from "lucide-react";
import { useState } from "react";
import { THEME_COOKIE, THEMES, type Theme } from "./theme";

const ICONS = { system: Monitor, light: Sun, dark: Moon } as const;
const LABELS = { system: "Use system theme", light: "Light theme", dark: "Dark theme" } as const;

/** Icon segmented switch; the pill slides to the chosen theme. */
export function ThemeSwitcher({ initial }: { initial: Theme }) {
  const [theme, setTheme] = useState(initial);

  function choose(next: Theme) {
    setTheme(next);
    const html = document.documentElement;
    if (next === "system") delete html.dataset.theme;
    else html.dataset.theme = next;
    document.cookie = `${THEME_COOKIE}=${next}; path=/; max-age=31536000; samesite=lax`;
  }

  return (
    <fieldset className="segmented segmented-icon m-0 min-w-0">
      <legend className="sr-only">Theme</legend>
      <span aria-hidden className="segmented-pill" style={{ "--i": THEMES.indexOf(theme), "--n": THEMES.length } as React.CSSProperties} />
      {THEMES.map((t) => {
        const Icon = ICONS[t];
        return (
          <button key={t} type="button" className="segmented-item" aria-pressed={t === theme} aria-label={LABELS[t]} title={LABELS[t]} onClick={() => choose(t)}>
            <Icon aria-hidden className="size-4" />
          </button>
        );
      })}
    </fieldset>
  );
}
