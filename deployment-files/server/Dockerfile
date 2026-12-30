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

FROM alpine:3.22.8@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f

RUN apk add --no-cache gcompat ca-certificates

WORKDIR /app

COPY --from=sv2-translator /opt/sv2-translator /opt/sv2-translator
COPY fleetd fleet-db-transition /app/

RUN mkdir -p /app/plugins
COPY proto-plugin antminer-plugin asicrs-plugin asicrs-config.yaml /app/plugins/
COPY virtual-plugin virtual-plugin.json /app/optional-plugins/

RUN ln -sf /opt/sv2-translator/run.sh /usr/local/bin/translator_sv2 \
 && chmod 755 /app/fleet-db-transition /app/fleetd /app/plugins/*-plugin /app/optional-plugins/virtual-plugin

EXPOSE 4000

CMD ["sh", "-c", "case \"${ENABLE_VIRTUAL_MINERS:-false}\" in true|1|yes|YES|on|ON) cp /app/optional-plugins/virtual-plugin /app/optional-plugins/virtual-plugin.json /app/plugins/ ;; esac; exec /app/fleetd"]
