import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  // "standalone" makes the build write .next/standalone: a small server.js
  // with only the files it needs. The Docker image copies that folder and
  // does not need node_modules or the source.
  output: "standalone",
  cacheComponents: true,
  partialPrefetching: true,
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },
};

export default nextConfig;
