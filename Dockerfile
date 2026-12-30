# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src
COPY . .

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/dewee-router ./cmd/dewee-router

# COPY --chmod applies the file mode to newly created destination directories
# too. Stage read-only files under traversable directories before copying them.
RUN install -D -m 0444 examples/free.json /packaging/etc/dewee-router/free.json && \
    install -D -m 0444 -t /packaging/usr/share/doc/dewee-router LICENSE NOTICE

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/dewee-router /usr/local/bin/dewee-router
COPY --from=builder /packaging/ /

EXPOSE 8080
USER nonroot:nonroot

ENTRYPOINT ["/usr/local/bin/dewee-router"]
CMD ["--config", "/etc/dewee-router/free.json", "--listen", "0.0.0.0:8080"]
