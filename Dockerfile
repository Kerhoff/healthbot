# syntax=docker/dockerfile:1

# Build on the host architecture and cross-compile, which is much faster than
# emulating the target under QEMU for a pure-Go binary.
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .

ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/healthbot ./cmd/bot

FROM gcr.io/distroless/static:nonroot

COPY --from=builder /out/healthbot /healthbot

EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/healthbot"]
