ARG GO_IMAGE=golang:1.26-alpine
ARG RUNTIME_IMAGE=alpine:3.23

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
COPY internal ./internal
COPY web ./web
ENV CGO_ENABLED=0
RUN go test -count=1 ./... && go vet ./...
ARG TARGETOS
ARG TARGETARCH
RUN GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/lan-steward .
RUN set -eu; mkdir -p /out/licenses; cp "$(go env GOROOT)/LICENSE" /out/licenses/go; \
    for name in github.com/miekg/dns golang.org/x/net golang.org/x/sync golang.org/x/sys; do \
      cp "$(go list -m -f '{{.Dir}}' "$name")/LICENSE" "/out/licenses/${name##*/}"; \
    done

FROM ${RUNTIME_IMAGE} AS sampler
RUN apk add --no-cache build-base linux-headers libbpf-dev clang llvm
WORKDIR /meter
COPY meter/ .
RUN make

FROM ${RUNTIME_IMAGE}
RUN apk add --no-cache libbpf ca-certificates iproute2 nftables iputils util-linux socat su-exec tzdata && \
    addgroup -g 10001 -S steward && adduser -D -H -u 10001 -S -G steward steward && \
    mkdir -p /app/.state /run/console && chown 10001:10001 /app/.state /run/console && \
    chmod 0700 /app/.state /run/console
COPY --from=sampler /meter/lan-meter /usr/local/bin/lan-meter
COPY --from=build /out/lan-steward /usr/local/bin/lan-steward
COPY --from=build /out/licenses/ /usr/share/licenses/lan-steward/
COPY LICENSE LICENSE-V2FLY /usr/share/licenses/lan-steward/
COPY meter/COPYING meter/count.bpf.c meter/flow.h /usr/share/licenses/lan-steward/meter/
COPY --chmod=755 deploy/docker/entrypoint /usr/local/bin/entrypoint
WORKDIR /app
ENV STEWARD_CONTAINER=1 STEWARD_CONSOLE_TRANSPORT=bridge STEWARD_CONSOLE_PORT=8788
USER 10001:10001
EXPOSE 8788/tcp
HEALTHCHECK --interval=20s --timeout=5s --start-period=15s --retries=3 CMD ["entrypoint", "health"]
ENTRYPOINT ["/usr/local/bin/entrypoint"]
CMD ["review"]
