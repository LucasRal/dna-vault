# syntax=docker/dockerfile:1

# The lab's image holds two programs: the lab service (Go) and the codec
# (Rust), which the lab runs to make the noisy copy of a sequence when its
# operator approves a read. Three stages: one per compiler, then a small
# runtime that receives only the two compiled programs.
#
# The build needs both codec/ and lab/, so it is built from the repository
# root:   docker build -f lab/Dockerfile .
#
# HOW THE CODEC IS REUSED
#
# The stage below is, line for line, the first stage of api/Dockerfile.worker.
# That is deliberate. Docker caches each build step under a key made of the
# instruction's text and the content of the files it uses. Two Dockerfiles
# with the same steps over the same files therefore share one cache entry:
# the codec is compiled once, and the second image gets it as "CACHED".
#
# So there is one codec, built from one source folder, in both zones. The
# platform uses it to encode and decode; the lab uses it only to simulate
# read errors. Neither image contains the Rust compiler or the source.
#
# If you change this stage, change it in both files, or the two images will
# each compile their own copy (correct, but slower).

# ---- Stage 1: build the codec (Rust) ---------------------------------------
# The Alpine variant of the Rust image links against musl, a small C library,
# and produces a static binary: one file that runs on any Linux, including the
# Alpine runtime below.
#
# Unlike the Go stage, this one runs on the TARGET platform. Building for
# another CPU therefore goes through emulation: slower, but with no
# cross-compilation set-up to maintain.
FROM rust:1.100-alpine AS codec

# The C headers that Rust's standard library links against.
RUN apk add --no-cache musl-dev

WORKDIR /src
COPY codec/ ./

# --locked: use exactly the versions in Cargo.lock, or fail.
# The two cache mounts keep downloaded crates and compiled dependencies
# between builds, on the build machine only: they are not part of any image.
# That is why the binary is copied out of target/ in the same step.
ARG TARGETARCH
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/target,id=codec-target-${TARGETARCH} \
    cargo build --release --locked --bin codec \
    && mkdir -p /out && cp target/release/codec /out/codec

# ---- Stage 2: build the lab (Go) -------------------------------------------
# The lab is its own Go module with no dependency outside the standard
# library, so there is nothing to download first.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS lab

ARG TARGETOS
ARG TARGETARCH

WORKDIR /src
COPY lab/ ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/lab .

# ---- Stage 3: run ----------------------------------------------------------
FROM alpine:3.23 AS runtime

# An ordinary user, and the vault folder owned by it. When Docker mounts a new
# named volume on /vault, it copies this ownership, so the lab can write to
# its vault without running as root.
RUN adduser -D -u 10001 app && mkdir /vault && chown app:app /vault && chmod 700 /vault
USER app

# Side by side on the PATH, so the lab finds the codec by its name.
COPY --from=codec /out/codec /usr/local/bin/codec
COPY --from=lab /out/lab /usr/local/bin/lab

# The operator page. The lab opens no other port.
EXPOSE 8090
ENTRYPOINT ["lab"]
