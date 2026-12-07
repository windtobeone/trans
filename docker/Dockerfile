# Stage 1: Build Vue 3 + Vuestic UI frontend
FROM node:20-alpine AS frontend-builder
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json* ./
RUN npm ci || npm install
COPY frontend/ ./
RUN npm run build

# Stage 2: Build Go backend (pure Go, no CGO required)
FROM golang:1.26-alpine AS backend-builder
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/trans-server ./cmd/server

# Stage 3: Minimal runtime image
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && \
    mkdir -p /app/static /data/db /data/tmp /data/files

WORKDIR /app
COPY --from=backend-builder /out/trans-server /app/trans-server
COPY --from=frontend-builder /src/frontend/dist /app/static

ENV TRANS_LISTEN_ADDR=":8080" \
    TRANS_DATA_DIR="/data" \
    TRANS_STATIC_DIR="/app/static"

VOLUME ["/data"]
EXPOSE 8080

ENTRYPOINT ["/app/trans-server"]
