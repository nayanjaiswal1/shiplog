import { GitCompareArrows, ListChecks, MessageSquareText, Tags } from "lucide-react";
import { Logo } from "@/components/logo";

const POINTS = [
  { icon: Tags, title: "Every PR, sorted", text: "New, changed, fixed or removed, from titles, labels and the files touched." },
  { icon: GitCompareArrows, title: "Any two versions", text: "Pick two tags and see what shipped between them, per feature, across repos." },
  { icon: ListChecks, title: "Gaps before release", text: "Features without tests or docs, CI failing at the tag, issues still open." },
  { icon: MessageSquareText, title: "Your AI writes the prose", text: "Release notes and test plans through MCP, grounded in the same facts." },
] as const;

/** Left panel of the sign-in page (lg and up). */
export function BrandPanel() {
  return (
    <>
      <Logo />
      <div className="flex max-w-md flex-col gap-8">
        <h2 className="text-3xl font-semibold leading-tight tracking-tight">Every release, accounted for.</h2>
        <ul className="flex flex-col gap-5">
          {POINTS.map(({ icon: Icon, title, text }) => (
            <li key={title} className="flex items-start gap-3">
              <span className="flex size-9 shrink-0 items-center justify-center rounded-md bg-primary/10 text-primary">
                <Icon aria-hidden className="size-5" />
              </span>
              <span className="flex flex-col gap-0.5">
                <span className="font-semibold">{title}</span>
                <span className="text-sm text-muted-foreground">{text}</span>
              </span>
            </li>
          ))}
        </ul>
      </div>
      <p className="max-w-sm text-sm text-muted-foreground">Reads PRs, tags, issues and CI runs. Writes nothing to GitHub.</p>
    </>
  );
}
