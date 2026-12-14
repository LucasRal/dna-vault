"use client";

import { useSearchParams } from "next/navigation";

import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/**
 * The two ways in. Both are plain links to routes of the portal that
 * redirect to the identity provider: a full page navigation, so <a> and not
 * next/link. The page the visitor first asked for travels along, and is
 * checked on the server before it is used (only a path inside the portal).
 */
export function WelcomeActions({ returnTo }: { returnTo: string | null }) {
  const query = returnTo ? `?return_to=${encodeURIComponent(returnTo)}` : "";
  return (
    <div className="flex flex-wrap gap-3">
      <a href={`/auth/login${query}`} className={cn(buttonVariants({ size: "lg" }), "px-4")}>
        Sign in
      </a>
      <a href={`/auth/register${query}`} className={cn(buttonVariants({ variant: "outline", size: "lg" }), "border-foreground/25 bg-card px-4")}>
        Create account
      </a>
    </div>
  );
}

/** Reads ?return_to= from the address. Split from the view so the view can
 *  be tested without a router. */
export function Welcome() {
  return <WelcomeActions returnTo={useSearchParams().get("return_to")} />;
}
