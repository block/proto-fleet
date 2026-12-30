FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS builder

WORKDIR /app/server/fake-ct1

# Copy go.mod files for dependency caching
COPY server/fake-ct1/go.mod server/fake-ct1/go.sum ./
COPY sdk/mdk/ /app/sdk/mdk/
RUN go mod download

# Copy source and build. fake-ct1 is a standalone module (not in go.work),
# so the build runs with the workspace disabled.
COPY server/fake-ct1/ ./
RUN CGO_ENABLED=0 GOOS=linux GOWORK=off go build -o /fake-ct1 .

# Final stage - minimal runtime image
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f

RUN apk add --no-cache ca-certificates wget

COPY --from=builder /fake-ct1 /fake-ct1

EXPOSE 8080 9095

ENTRYPOINT ["/fake-ct1"]
