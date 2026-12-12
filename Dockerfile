# HomeMail as a container image, built in two stages.
#
# Stage 1 has the whole Go toolchain (hundreds of MB) and compiles the
# program. Stage 2 keeps only the result: one static binary, on a base image
# that holds little more than CA certificates, so the image stays small and
# has almost nothing an attacker could use.
#
#   docker build -t homemail .
#
# The releases publish it for amd64 and arm64 (see release.yml). The build
# stage runs on the builder's own platform and Go compiles for the target,
# so no emulation is needed.

# --- Stage 1: build ----------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build

WORKDIR /src

# Dependencies first, in a layer of their own: Docker reuses it as long as
# go.mod and go.sum are unchanged, so a code change does not download them
# again.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# The version the program reports, such as v0.2.0. .git is not sent to the
# builder, so Go cannot find it out by itself; without it, "dev".
#   docker build --build-arg VERSION=$(git describe --tags) -t homemail .
ARG VERSION=
# The platform the image is for, set by docker build (linux and amd64 or
# arm64).
ARG TARGETOS TARGETARCH
# CGO_ENABLED=0: pure Go, no C libraries, so the binary runs on any Linux.
# -trimpath drops the build machine's paths; -s -w drop debug symbols; -X
# writes the version in.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X github.com/vedranw/homemail/internal/version.Version=${VERSION}" \
    -o /out/homemail ./cmd/homemail
# The folder for the secret key; the final image has no shell to make it.
RUN mkdir -p /out/data

# --- Stage 2: run ------------------------------------------------------------
# distroless/static: CA certificates (needed for TLS to the mail server),
# time zone data and a non-root user, and no shell or package manager.
FROM gcr.io/distroless/static-debian12:nonroot

# Where the image comes from; GitHub shows the package on the repository's
# page because of the source.
LABEL org.opencontainers.image.title="HomeMail" \
      org.opencontainers.image.description="Fast webmail for any IMAP account, on your own server" \
      org.opencontainers.image.source="https://github.com/vedranw/homemail" \
      org.opencontainers.image.licenses="MIT"

COPY --from=build /out/homemail /homemail
# /data holds the secret key the server makes for the passwords of mail
# accounts (unless SECRET_KEY is set). It belongs to the user the server
# runs as (65532 is distroless's nonroot), so a volume mounted there is
# writable for it; docker-compose.yml mounts one.
COPY --from=build --chown=65532:65532 /out/data /data
ENV SECRET_KEY_FILE=/data/secret.key

# Never root inside the container.
USER nonroot:nonroot

# In a container the server must listen on all its interfaces; who can reach
# it is decided by the published port (see docker-compose.yml).
ENV HTTP_ADDR=0.0.0.0:8080
EXPOSE 8080

ENTRYPOINT ["/homemail"]
CMD ["serve"]
