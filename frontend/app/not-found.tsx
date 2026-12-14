import Link from "next/link";
import { Compass } from "lucide-react";
import { Button } from "@/shared/ui/button";
import { EmptyState } from "@/shared/ui/empty-state";

// Renders inside the app shell for app routes, on its own for anything else.
export default function NotFound() {
  return (
    <div className="flex min-h-[70dvh] items-center justify-center">
      <EmptyState
        icon={<Compass />}
        title="Page not found"
        action={
          <Button asChild>
            <Link href="/projects" className="hover:no-underline">
              Back to projects
            </Link>
          </Button>
        }
      >
        This page does not exist, or it belongs to another account.
      </EmptyState>
    </div>
  );
}
