/** shiplog mark: a log rail with three entries, the newest one marked. */
export function Logo({ className }: { className?: string }) {
  return (
    <span className={`inline-flex items-center gap-2 text-base font-bold tracking-tight text-foreground ${className ?? ""}`}>
      <svg viewBox="0 0 24 24" aria-hidden className="size-7 shrink-0">
        <rect width="24" height="24" rx="6" className="fill-primary" />
        <path d="M7 6v12" strokeWidth="1.6" strokeLinecap="round" className="stroke-primary-foreground/50" />
        <circle cx="7" cy="7" r="2" className="fill-primary-foreground" />
        <circle cx="7" cy="12" r="1.4" className="fill-primary-foreground/70" />
        <circle cx="7" cy="17" r="1.4" className="fill-primary-foreground/70" />
        <path d="M11 7h7M11 12h5M11 17h6" strokeWidth="1.8" strokeLinecap="round" className="stroke-primary-foreground" />
      </svg>
      shiplog
    </span>
  );
}
