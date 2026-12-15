# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev COMMIT=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/plex-exporter ./cmd/plex-exporter

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/plex-exporter /plex-exporter
COPY LICENSE NOTICE /usr/share/doc/plex-exporter/
LABEL org.opencontainers.image.licenses="Apache-2.0"
EXPOSE 10065
USER nonroot:nonroot
ENTRYPOINT ["/plex-exporter"]
