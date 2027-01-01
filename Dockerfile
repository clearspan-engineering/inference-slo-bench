# syntax=docker/dockerfile:1

FROM golang:1.24-bookworm AS builder

WORKDIR /src
COPY go.mod ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/

ARG VERSION=v0.1.0
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/inference-slo-bench \
    ./cmd/inference-slo-bench

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/inference-slo-bench /usr/local/bin/inference-slo-bench

USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/inference-slo-bench"]
