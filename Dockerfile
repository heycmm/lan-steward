ARG GO_IMAGE=golang:1.26-alpine
ARG RUNTIME_IMAGE=alpine:3.23

FROM ${GO_IMAGE} AS build
WORKDIR /src
RUN apk add --no-cache gcc musl-dev
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
COPY cmd/lan-status ./cmd/lan-status
COPY internal ./internal
COPY web ./web
ENV CGO_ENABLED=1
RUN go test -count=1 ./... && go vet ./...
ARG TARGETOS
ARG TARGETARCH
ARG STEWARD_REVISION
RUN if [ -n "$STEWARD_REVISION" ]; then test "${#STEWARD_REVISION}" -eq 40 && echo "$STEWARD_REVISION" | grep -Eq '^[0-9a-f]{40}$' || exit 1; fi && \
    GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -tags netgo,osusergo -trimpath -buildvcs=false -ldflags="-s -w${STEWARD_REVISION:+ -X main.buildRevision=$STEWARD_REVISION}" -o /out/lan-steward .
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/lan-status ./cmd/lan-status
RUN set -eu; mkdir -p /out/licenses; cp "$(go env GOROOT)/LICENSE" /out/licenses/go; \
    for name in github.com/miekg/dns golang.org/x/net golang.org/x/sync golang.org/x/sys; do \
      cp "$(go list -m -f '{{.Dir}}' "$name")/LICENSE" "/out/licenses/${name##*/}"; \
    done

FROM ${RUNTIME_IMAGE} AS ndpi
WORKDIR /ndpi
RUN apk add --no-cache build-base linux-headers autoconf automake libtool pkgconf curl ca-certificates
RUN curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 --speed-time 60 --speed-limit 1024 -o /tmp/ndpi.tar.gz https://codeload.github.com/ntop/nDPI/tar.gz/refs/tags/5.0 && \
    echo "8b0d3dc0c8a6a68578e09a18c922021ef6458d4aca1c7a20ce04efc267aa9ea5  /tmp/ndpi.tar.gz" | sha256sum -c - && \
    tar xzf /tmp/ndpi.tar.gz --strip-components=1 && rm /tmp/ndpi.tar.gz
RUN ./autogen.sh && ./configure --prefix=/usr --with-only-libndpi && \
    make -j4 -C src/lib && make -C src/lib install DESTDIR=/ndpi-out && \
    cp -L /ndpi-out/usr/lib/libndpi.so.5 /ndpi-out/libndpi.so.5 && strip --strip-unneeded /ndpi-out/libndpi.so.5 && ldd /ndpi-out/libndpi.so.5

FROM ndpi AS sensor
WORKDIR /meter
COPY meter/Makefile meter/inspect*.h meter/inspect.c ./
RUN make lan-inspect NDPI_PREFIX=/ndpi-out/usr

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
COPY --from=sensor /meter/lan-inspect /usr/local/bin/lan-inspect
COPY --from=ndpi /ndpi-out/libndpi.so.5 /usr/lib/libndpi.so.5
COPY --from=ndpi /ndpi/COPYING /usr/share/licenses/lan-steward/ndpi/LGPL-3.0
COPY --from=ndpi /usr/share/automake-*/COPYING /usr/share/licenses/lan-steward/ndpi/
COPY --from=build /out/lan-steward /usr/local/bin/lan-steward
COPY --from=build /out/lan-status /usr/local/bin/lan-status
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
