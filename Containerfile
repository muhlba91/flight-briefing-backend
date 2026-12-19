FROM docker.io/library/golang:1.27.5-trixie@sha256:261318a21dda88645cf53c3b637541e430b830b17fe6254b4efad80d352934d2 AS build

ARG VERSION=local
ARG GITSHA=unknown

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN ldflags="-s -w -X main.Version=${VERSION} -X main.Gitsha=${GITSHA}" \
    && CGO_ENABLED=0 go build -trimpath -ldflags "${ldflags}" -o /out/flight-briefing-backend ./cmd/flight-briefing-backend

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
COPY --from=build --chmod=555 /out/flight-briefing-backend /opt/flight-briefing-backend

EXPOSE 8080/tcp 9090/tcp

ENTRYPOINT ["/opt/flight-briefing-backend"]
CMD ["serve"]
