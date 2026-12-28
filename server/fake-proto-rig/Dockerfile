FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS builder

WORKDIR /app

# Copy go.mod files for dependency caching
COPY server/go.mod server/go.sum ./server/
COPY server/fake-proto-rig/go.mod ./server/fake-proto-rig/
COPY sdk/mdk/ ./sdk/mdk/

# Download dependencies
WORKDIR /app/server
RUN go mod download

WORKDIR /app/server/fake-proto-rig
RUN go mod download

# Copy server code (needed for generated types)
WORKDIR /app
COPY server/ ./server/

# Build the fake-proto-rig binary
WORKDIR /app/server/fake-proto-rig
RUN CGO_ENABLED=0 GOOS=linux go build -o /fake-proto-rig .

# Final stage - minimal runtime image
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f

RUN apk add --no-cache ca-certificates wget

COPY --from=builder /fake-proto-rig /fake-proto-rig

EXPOSE 8080

ENTRYPOINT ["/fake-proto-rig"]
