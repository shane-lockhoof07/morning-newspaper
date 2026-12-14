# Base images pinned by digest (multi-arch index): a rebuild gets the same
# bytes on amd64 and the Pi's arm64. Bump deliberately.
ARG GO_IMAGE=golang:1.27-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1
ARG RUN_IMAGE=gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

# Build: a static binary (modernc.org/sqlite is pure Go, so no cgo).
FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/paper ./cmd/paper
RUN mkdir -p /out/empty

# Run: no shell, no package manager, non-root. CA certificates and time
# zones come with the image (and the binary embeds tzdata anyway).
FROM ${RUN_IMAGE}
COPY --from=build /out/paper /paper
COPY --from=build --chown=65532:65532 /out/empty /var/lib/paper
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/paper"]
CMD ["serve"]
