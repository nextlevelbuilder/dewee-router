# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src
COPY . .

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/dewee-router ./cmd/dewee-router

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/dewee-router /usr/local/bin/dewee-router

COPY --chmod=0444 examples/free.json /etc/dewee-router/free.json
COPY --chmod=0444 LICENSE NOTICE /usr/share/doc/dewee-router/

EXPOSE 8080
USER nonroot:nonroot

ENTRYPOINT ["/usr/local/bin/dewee-router"]
CMD ["--config", "/etc/dewee-router/free.json", "--listen", "0.0.0.0:8080"]
