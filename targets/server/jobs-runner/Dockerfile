# Build context: assembled staging root.
# Build: docker build -f "$BUILD_DIR/targets/server/jobs-runner/Dockerfile" "$WORKSPACE_DIR"
FROM golang:1.26-alpine AS builder

WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
ARG VERSION=dev
ARG BOM_DIGEST=""
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
      -ldflags="-s -w -X main.version=${VERSION} -X main.bomDigest=${BOM_DIGEST}" \
      -o /out/jobs-runner ./cmd/jobs-runner

FROM alpine:3.23
RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=builder /out/jobs-runner /app/jobs-runner
COPY server/etc/jobs-runner.docker.yaml /app/etc/jobs-runner.yaml
USER app
ENTRYPOINT ["/app/jobs-runner", "-f", "/app/etc/jobs-runner.yaml"]
