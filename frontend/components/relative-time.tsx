const UNITS: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 31536000],
  ["month", 2592000],
  ["day", 86400],
  ["hour", 3600],
  ["minute", 60],
];

const rtf = new Intl.RelativeTimeFormat("en", { numeric: "auto" });

/** "3 hours ago", with the exact time on hover and for screen readers via <time dateTime>. */
export function RelativeTime({ iso }: { iso: string }) {
  const date = new Date(iso);
  // Server component: rendered once per request, so reading the clock here is stable.
  // eslint-disable-next-line react/purity
  const seconds = (date.getTime() - Date.now()) / 1000;
  const [unit, size] = UNITS.find(([, s]) => Math.abs(seconds) >= s) ?? ["second", 1];
  return (
    <time dateTime={iso} title={date.toLocaleString("en")}>
      {Math.abs(seconds) < 60 ? "just now" : rtf.format(Math.round(seconds / size), unit)}
    </time>
  );
}
