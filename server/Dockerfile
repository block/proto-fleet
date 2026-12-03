# Use the official Go image as a base image
FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS builder

RUN apk add git

RUN go install github.com/go-delve/delve/cmd/dlv@v1.27.0

# Set the working directory inside the container
WORKDIR /app

# Copy go module files
COPY server/go.mod server/go.sum ./
COPY sdk/mdk/ /sdk/mdk/

# Download Go dependencies
RUN go mod download

# Copy the source code into the container
COPY server/ ./

# Build the Go application
RUN go build -gcflags="all=-N -l" -o out/ -v ./...

FROM stratumv2/translator_sv2:v0.9.2@sha256:096eb6aa2e9d8d59feb347145e08a3a1a044491e013f0ed935f1044d8455b1ef AS sv2-translator
RUN set -eu; \
    mkdir -p /opt/sv2-translator/lib; \
    cp /app/translator_sv2 /opt/sv2-translator/translator_sv2; \
    loader=$(ls /lib/ld-linux-*.so.* /lib64/ld-linux-*.so.* 2>/dev/null | head -n 1); \
    loader_real=$(readlink -f "$loader"); \
    libdir=$(dirname "$loader_real"); \
    cp -L "$loader_real" /opt/sv2-translator/lib/ld-linux.so; \
    for lib in libc.so.6 libm.so.6 libgcc_s.so.1 libpthread.so.0 libdl.so.2 libresolv.so.2 libnss_dns.so.2 libnss_files.so.2; do \
      [ -e "$libdir/$lib" ] && cp -L "$libdir/$lib" /opt/sv2-translator/lib/; \
    done; \
    chmod 755 /opt/sv2-translator/translator_sv2 /opt/sv2-translator/lib/ld-linux.so; \
    printf '#!/bin/sh\nexec /opt/sv2-translator/lib/ld-linux.so --library-path /opt/sv2-translator/lib /opt/sv2-translator/translator_sv2 "$@"\n' > /opt/sv2-translator/run.sh; \
    chmod 755 /opt/sv2-translator/run.sh

FROM alpine:3.22.8@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f AS runner

RUN apk add --no-cache ca-certificates

# Set the working directory
WORKDIR /app

# Copy the binary from builder and set permissions
COPY --from=sv2-translator /opt/sv2-translator /opt/sv2-translator
COPY --from=builder /go/bin/dlv /app/dlv
COPY --from=builder /app/out/fleetd /app/fleetd

RUN ln -sf /opt/sv2-translator/run.sh /usr/local/bin/translator_sv2 \
 && chmod 755 /app/fleetd

# Create plugins directory
# Plugins are typically mounted via docker-compose volume for local dev
# For CI/E2E, plugins must be built before docker build and will be copied here
RUN mkdir -p /app/plugins

# Expose the port your application listens on
EXPOSE 4000

# Debugging port
EXPOSE 40000

# Command to run when the container starts
CMD ["/app/dlv", "--listen=:40000", "--headless=true", "--continue", "--api-version=2", "--accept-multiclient", "exec", "/app/fleetd"]
