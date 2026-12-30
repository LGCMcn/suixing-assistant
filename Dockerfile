FROM --platform=$BUILDPLATFORM golang:1.26.3-alpine AS build
WORKDIR /src
ENV GOTOOLCHAIN=local CGO_ENABLED=0 GOMAXPROCS=2
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
COPY internal/ ./internal/
COPY web/ ./web/
ARG TARGETARCH
RUN GOOS=linux GOARCH=$TARGETARCH go build -p 2 -mod=readonly -trimpath -buildvcs=false -o /out/assistant .

FROM alpine:3.23
RUN apk add --no-cache bash ca-certificates curl nginx tini \
    && addgroup -S -g 10001 suixing \
    && adduser -S -D -H -u 10001 -G suixing -s /sbin/nologin suixing \
    && mkdir -p /var/lib/suixing/data /var/lib/suixing/private \
    && chown 10001:10001 /var/lib/suixing/data /var/lib/suixing/private \
    && chmod 0700 /var/lib/suixing/data /var/lib/suixing/private
ENV PORT=9000 PUBLIC_ORIGIN=http://127.0.0.1:8080 \
    DATA_DIR=/var/lib/suixing/data KEY_DIR=/var/lib/suixing/private
COPY --from=build /out/assistant /usr/local/bin/assistant
COPY deploy/nginx.conf /etc/nginx/nginx.conf
COPY --chmod=0555 deploy/entrypoint.sh deploy/healthcheck.sh /usr/local/bin/
USER 10001:10001
RUN test -x /sbin/tini && bash -n /usr/local/bin/entrypoint.sh \
    && sh -n /usr/local/bin/healthcheck.sh && nginx -e stderr -t -c /etc/nginx/nginx.conf
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=8s --start-period=30s --retries=3 CMD ["/usr/local/bin/healthcheck.sh"]
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/entrypoint.sh"]
