# syntax=docker/dockerfile:1

# A multi-stage build: each FROM starts a new stage, and only the last one
# becomes the image. The first stage has the whole Go toolchain (about 300 MB)
# and compiles the program; the last stage is a tiny system with only the
# compiled program copied in. Nothing from the build stage ships.

# ---- Stage 1: build --------------------------------------------------------
# $BUILDPLATFORM is the machine doing the build. Running the compiler natively
# there (and cross-compiling, below) is much faster than emulating the target.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build

# Filled in by Docker with the platform being built for: linux and arm64 on
# your Mac, linux and amd64 on a typical server.
ARG TARGETOS
ARG TARGETARCH

WORKDIR /src

# Copy the dependency list first and download them. Docker caches each step:
# as long as go.mod and go.sum do not change, this slow step is reused, even
# when the source code below changes.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# CGO_ENABLED=0 makes a static binary with no system libraries to find at run
# time. GOOS/GOARCH cross-compile for the target. -trimpath and -ldflags remove
# local paths and debug tables, for a smaller, reproducible binary.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

# ---- Stage 2: run ----------------------------------------------------------
# A minimal Linux (about 9 MB). It gives us a shell for debugging and wget for
# the health check; the program itself needs nothing from it.
FROM alpine:3.23 AS runtime

# Run as an ordinary user, not root: if the program is ever compromised, it
# has no rights over the container's system.
RUN adduser -D -u 10001 app
USER app

# The one thing taken from the build stage.
COPY --from=build /out/api /usr/local/bin/api

EXPOSE 8080
ENTRYPOINT ["api"]
