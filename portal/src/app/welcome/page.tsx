import { Suspense } from "react";

import { SiteHeader } from "@/components/site-header";
import { Welcome, WelcomeActions } from "@/components/welcome";

// What a visitor sees before signing in, when users sign in
// (AUTH_MODE=oidc). In token mode this page is never shown: the page guard
// sends it home (lib/server/auth/guard.ts).
//
// The Suspense boundary is there because Welcome reads the address
// (?return_to=), which is not known when the page's shell is prerendered.
// Until it is, the same two links are shown without it.
export default function WelcomePage() {
  return (
    <div className="flex flex-1 flex-col">
      <SiteHeader />
      <main className="mx-auto w-full max-w-5xl flex-1 px-6 py-10">
        <div className="max-w-prose space-y-5">
          <h1 className="text-3xl font-semibold tracking-tight">Store a file as DNA</h1>
          <p className="text-muted-foreground">
            Your file is encrypted in this browser, with a key only you keep. A lab then writes it as DNA. Without
            your key, nobody can read it.
          </p>
          <Suspense fallback={<WelcomeActions returnTo={null} />}>
            <Welcome />
          </Suspense>
          <p className="text-sm text-muted-foreground">
            You sign in, or create your account, on the identity provider&apos;s own page. This site never sees
            your password.
          </p>
        </div>
      </main>
    </div>
  );
}
