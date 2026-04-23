# Stage 1: Build binary Go
FROM golang:1.22-alpine AS builder

WORKDIR /build

# Download dependensi terlebih dahulu (cache layer Docker)
COPY go.mod go.sum ./
RUN go mod download

# Salin seluruh source dan build binary statis
COPY . .
RUN CGO_ENABLED=0 go build -o txmit .

# ─────────────────────────────────────────
# Stage 2: Runtime image minimal
FROM alpine:3.19

# tzdata untuk timezone, ca-certificates untuk HTTPS
RUN apk add --no-cache tzdata ca-certificates

WORKDIR /app

# Salin binary dan file frontend dari stage builder
COPY --from=builder /build/txmit /app/txmit
COPY frontend/ /app/frontend/

EXPOSE 5010

CMD ["/app/txmit"]
