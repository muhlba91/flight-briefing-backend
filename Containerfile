FROM --platform=$BUILDPLATFORM docker.io/library/golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=local
ARG GITSHA=unknown

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    ldflags="-s -w -X main.Version=${VERSION} -X main.Gitsha=${GITSHA}" \
    && GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" CGO_ENABLED=0 go build -trimpath -ldflags "${ldflags}" -o /out/flight-briefing-backend ./cmd/flight-briefing-backend

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

ARG VERSION=local
ARG GITSHA=unknown

LABEL org.opencontainers.image.source="https://github.com/muhlba91/flight-briefing-backend"
LABEL org.opencontainers.image.title="flight-briefing-backend"
LABEL org.opencontainers.image.description="Backend of a VFR flight briefing assistant."
LABEL org.opencontainers.image.licenses="AGPL-3.0-only"
LABEL org.opencontainers.image.url="https://github.com/muhlba91/flight-briefing-backend"
LABEL org.opencontainers.image.version="${VERSION}"
LABEL org.opencontainers.image.revision="${GITSHA}"

USER 20000:20000
COPY --from=builder --chmod=555 /out/flight-briefing-backend /opt/flight-briefing-backend
COPY --chmod=444 THIRD_PARTY_NOTICES.md /opt/THIRD_PARTY_NOTICES.md

EXPOSE 8080/tcp 9090/tcp

ENTRYPOINT ["/opt/flight-briefing-backend"]
CMD ["serve"]
