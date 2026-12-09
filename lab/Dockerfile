# syntax=docker/dockerfile:1

# The lab's image. Same two stages as the API's: a build stage with the Go
# toolchain, and a small runtime stage that receives only the program.
# The lab is its own Go module with no dependency outside the standard
# library, so there is nothing to download first.

# ---- Stage 1: build --------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build

ARG TARGETOS
ARG TARGETARCH

WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/lab .

# ---- Stage 2: run ----------------------------------------------------------
FROM alpine:3.23 AS runtime

# An ordinary user, and the vault folder owned by it. When Docker mounts a new
# named volume on /vault, it copies this ownership, so the lab can write to
# its vault without running as root.
RUN adduser -D -u 10001 app && mkdir /vault && chown app:app /vault && chmod 700 /vault
USER app

COPY --from=build /out/lab /usr/local/bin/lab

# The operator page. The lab opens no other port.
EXPOSE 8090
ENTRYPOINT ["lab"]
