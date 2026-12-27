# Build stage
FROM golang:1.27-alpine AS builder

WORKDIR /app

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy source
COPY . .

# Build
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath -ldflags "-s -w -X main.Version=${VERSION}" -o /finops ./cmd/finops

# Runtime stage
FROM alpine:3.25

# Install ca-certificates for HTTPS
RUN apk add --no-cache ca-certificates tzdata

WORKDIR /app

# Copy binary
COPY --from=builder /finops /usr/local/bin/finops
COPY LICENSE SECURITY.md THIRD_PARTY_NOTICES.txt /usr/share/doc/finops/

# Create non-root user
RUN addgroup -g 1000 finops && \
    adduser -u 1000 -G finops -s /bin/sh -D finops
USER finops

ENTRYPOINT ["finops"]
CMD ["--help"]
