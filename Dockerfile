# syntax=docker/dockerfile:1
# Both bases are pinned to a digest, so a rebuild can't change them unseen; Dependabot proposes updates.
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/supervisarr ./cmd/supervisarr

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/supervisarr /supervisarr
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=10s --start-period=1m --retries=3 CMD ["/supervisarr", "-healthcheck"]
ENTRYPOINT ["/supervisarr"]
