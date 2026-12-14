"use client";

import { useQuery } from "@tanstack/react-query";

import { Button } from "@/components/ui/button";

/** What /auth/me answers: a mode, and at most a name. Never a token. */
export type Who = { mode: "token" } | { mode: "oidc"; signedIn: false } | { mode: "oidc"; signedIn: true; name: string };

/**
 * The right corner of the header: who is signed in, and the way out.
 *
 * It asks the portal's own server (/auth/me), because the page cannot read
 * the session cookie: it is HttpOnly. The answer holds a name and nothing
 * else.
 */
export function UserMenu() {
  const { data } = useQuery({
    queryKey: ["me"],
    queryFn: async (): Promise<Who> => {
      const response = await fetch("/auth/me", { cache: "no-store" });
      if (!response.ok) throw new Error(`/auth/me answered ${response.status}`);
      return (await response.json()) as Who;
    },
    staleTime: 60_000,
  });
  return <UserMenuView who={data} />;
}

export function UserMenuView({ who }: { who: Who | undefined }) {
  if (!who) return null;
  if (who.mode === "token") return <span className="text-sm text-muted-foreground">Demo</span>;
  if (!who.signedIn) {
    // A plain link, not next/link: /auth/login answers with a redirect to
    // another site, which is a full page navigation.
    return (
      <a href="/auth/login" className="text-sm font-medium underline underline-offset-4">
        Sign in
      </a>
    );
  }
  return (
    <div className="flex items-center gap-3">
      <span className="text-sm text-muted-foreground">
        Signed in as <span className="font-medium text-foreground">{who.name}</span>
      </span>
      {/* A form that POSTs: signing out changes something, so it is never
          a link, and it works even if this page's script did not load. */}
      <form action="/auth/logout" method="post">
        <Button type="submit" variant="outline" size="sm">
          Sign out
        </Button>
      </form>
    </div>
  );
}
