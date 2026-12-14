"use client";

import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";

// When users sign in (AUTH_MODE=oidc), the portal's routes answer 401 with
// the code "signed_out" once the session is gone: it expired, or the user
// signed out in another tab. Whatever was being asked, the answer is the
// same: go and sign in, then come back to this page.
function whenSignedOut(error: unknown) {
  const refused = error as { status?: number; code?: string } | null;
  if (refused?.status !== 401 || refused.code !== "signed_out") return;
  const here = window.location.pathname + window.location.search;
  // A full navigation on purpose: /auth/login is a route that redirects to
  // another site (the identity provider), not a page of this app.
  // eslint-disable-next-line @next/next/no-location-assign-relative-destination
  window.location.assign(`/auth/login?return_to=${encodeURIComponent(here)}`);
}

export function Providers({ children }: { children: React.ReactNode }) {
  // One client per browser tab, created once.
  const [client] = useState(
    () =>
      new QueryClient({
        queryCache: new QueryCache({ onError: whenSignedOut }),
        mutationCache: new MutationCache({ onError: whenSignedOut }),
        defaultOptions: {
          // An upload is never retried by itself: the customer decides.
          mutations: { retry: false },
        },
      }),
  );
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}
