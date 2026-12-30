FROM --platform=$BUILDPLATFORM golang:1.26.3-alpine AS build
WORKDIR /src
ENV GOTOOLCHAIN=local CGO_ENABLED=0 GOMAXPROCS=2
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
COPY internal/ ./internal/
COPY cmd/sakura-panel/ ./cmd/sakura-panel/
COPY web/ ./web/
ARG TARGETARCH
RUN GOOS=linux GOARCH=$TARGETARCH go build -p 2 -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o /out/assistant .
RUN GOOS=linux GOARCH=$TARGETARCH go build -p 2 -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o /out/sakura-panel ./cmd/sakura-panel

# Official Linux x86-64 launcher archive, including the embedded WebUI and frpc.
FROM --platform=$BUILDPLATFORM alpine:3.23 AS sakura
RUN apk add --no-cache ca-certificates curl zstd
RUN curl -q -fsSL --proto '=https' --proto-redir '=https' --retry 3 \
       https://nya.globalslb.net/natfrp/client/launcher-unix/3.1.9/natfrp-service_linux_amd64.tar.zst -o /tmp/launcher.tar.zst \
    && echo "43130a2066c37b636459785ed33215e2bfb4af6b5f7480c2fb079e2667a0b8ac  /tmp/launcher.tar.zst" | sha256sum -c - \
    && mkdir /out && zstd -d /tmp/launcher.tar.zst -o /tmp/launcher.tar \
    && tar -xf /tmp/launcher.tar -C /out natfrp-service frpc \
    && chmod 0555 /out/natfrp-service /out/frpc

FROM alpine:3.23 AS server
RUN apk add --no-cache bash ca-certificates curl nginx tini \
    && addgroup -S -g 10001 suixing \
    && adduser -S -D -H -u 10001 -G suixing -s /sbin/nologin suixing \
    && mkdir -p /var/lib/suixing/data /var/lib/suixing/private /opt/suixing /run/secrets \
    && chown 10001:10001 /var/lib/suixing/data /var/lib/suixing/private \
    && chmod 0700 /var/lib/suixing/data /var/lib/suixing/private
ENV PORT=9000 PUBLIC_ORIGIN=http://127.0.0.1:8080 \
    SUI_CVM_ENABLED=0 SUI_CVM_TRANSPORT=ssh SUI_CVM_SSH_PRIVATE_KEY_FILE=/run/secrets/cvm_login SUI_FRP_ENABLED=0 \
    DATA_DIR=/var/lib/suixing/data KEY_DIR=/var/lib/suixing/private
COPY --from=build /out/assistant /usr/local/bin/assistant
COPY LICENSE NAS部署.md docs/cvm-config.md docs/cvm-ssh.md /opt/suixing/
COPY deploy/nginx.conf /etc/nginx/nginx.conf
COPY --chmod=0555 deploy/entrypoint.sh deploy/healthcheck.sh /usr/local/bin/
USER 10001:10001
RUN test -x /sbin/tini && bash -n /usr/local/bin/entrypoint.sh \
    && sh -n /usr/local/bin/healthcheck.sh && nginx -e stderr -t -c /etc/nginx/nginx.conf
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=8s --start-period=30s --retries=3 CMD ["/usr/local/bin/healthcheck.sh"]
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/entrypoint.sh"]

# Downloaded only at build time. Secrets and APK signing material stay outside.
FROM server AS bundled
USER root
ARG TARGETARCH
ENV SUI_FRP_ENABLED=panel SUI_CONSOLE_ADDR=0.0.0.0:7101 SUI_CVM_ENABLED=web
COPY --from=sakura /out/ /usr/local/bin/
COPY --from=build --chmod=0555 /out/sakura-panel /usr/local/bin/sakura-panel
COPY --chmod=0444 deploy/bundle/suixing.apk /opt/suixing/suixing.apk
RUN test "$TARGETARCH" = amd64 && test -s /opt/suixing/suixing.apk \
    && mkdir /var/lib/suixing/sakura \
    && chown 10001:10001 /var/lib/suixing/sakura \
    && chmod 0700 /var/lib/suixing/sakura \
    && sha256sum /opt/suixing/suixing.apk | cut -d ' ' -f1 > /opt/suixing/suixing.apk.sha256
USER 10001:10001
RUN NATFRP_SERVICE_WD=/tmp natfrp-service --version && frpc -v && test -s /opt/suixing/suixing.apk.sha256
EXPOSE 7101/tcp 7102/tcp
LABEL org.opencontainers.image.title="SuiXing Assistant" org.opencontainers.image.version="0.4.0" \
      org.opencontainers.image.source="https://github.com/LGCMcn/suixing-assistant"
