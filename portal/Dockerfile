# syntax=docker/dockerfile:1

# The portal's image, in three stages: install, build, run. The last stage
# holds only Next's "standalone" output: a small server.js with the files it
# needs. No source, no node_modules folder, no build tools.
#
# Built from this folder:   docker build portal

# ---- Stage 1: install the dependencies -------------------------------------
# --platform=$BUILDPLATFORM: run this stage on the machine's own CPU even when
# the image is being built for another one. Installing and building are slow
# under emulation, and what the build produces is JavaScript, which is the
# same for every CPU.
FROM --platform=$BUILDPLATFORM node:24-alpine AS deps
WORKDIR /app
# Only the two files that list the dependencies, so this layer is reused
# until one of them changes. `npm ci` installs exactly what the lock file says.
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci

# ---- Stage 2: build ---------------------------------------------------------
FROM --platform=$BUILDPLATFORM node:24-alpine AS build
WORKDIR /app
ENV NEXT_TELEMETRY_DISABLED=1
COPY --from=deps /app/node_modules ./node_modules
COPY . .
# No secret is needed to build: API_URL and CUSTOMER_TOKEN are read by the
# server when a request arrives, never baked into the image.
RUN npm run build

# ---- Stage 3: run -----------------------------------------------------------
FROM node:24-alpine AS runtime
WORKDIR /app
ENV NODE_ENV=production NEXT_TELEMETRY_DISABLED=1 PORT=3000 HOSTNAME=0.0.0.0
# The image already has an ordinary user named "node".
USER node
COPY --from=build --chown=node:node /app/.next/standalone ./
# The standalone folder leaves out the static files (the page's JavaScript
# and CSS); they are copied next to it and server.js serves them.
COPY --from=build --chown=node:node /app/.next/static ./.next/static

EXPOSE 3000
CMD ["node", "server.js"]
