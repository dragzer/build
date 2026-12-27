# Build context: assembled staging root (contains backend/, frontend/, deploy/).
# Build: docker build -f "$BUILD_DIR/targets/backend/admin-api/Dockerfile" "$WORKSPACE_DIR"
FROM golang:1.26-alpine AS builder

WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
ARG VERSION=dev
ARG BOM_DIGEST=""
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
      -ldflags="-s -w -X main.version=${VERSION} -X main.bomDigest=${BOM_DIGEST}" \
      -o /out/admin-api ./cmd/admin-api

FROM alpine:3.23
RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=builder /out/admin-api /app/admin-api
COPY backend/etc/admin-api.docker.yaml /app/etc/admin-api.yaml
RUN mkdir -p /app/data/uploads && chown -R app:app /app
USER app
EXPOSE 5280
ENTRYPOINT ["/app/admin-api", "-f", "/app/etc/admin-api.yaml"]
