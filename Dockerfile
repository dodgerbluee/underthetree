FROM --platform=$BUILDPLATFORM node:24-bookworm-slim AS frontend
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/angular.json web/tsconfig.json ./
COPY web/src ./src
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY migrations ./migrations
ENV CGO_ENABLED=0
RUN go vet ./... && go test -trimpath ./...
ARG TARGETOS TARGETARCH VERSION=dev SOURCE_URL=https://github.com/dodgerbluee/underthetree
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION -X main.sourceURL=$SOURCE_URL" -o /out/christmas .

FROM alpine:3.25
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata su-exec && adduser -D -H -u 10001 app && mkdir /data && chown app:app /data
WORKDIR /app
COPY --from=backend /out/christmas /usr/local/bin/christmas
COPY --from=frontend /src/web/dist/gift-tracker/browser /app/web
COPY LICENSE NOTICE /app/
COPY docker-entrypoint.sh /usr/local/bin/
ENV ADDR=0.0.0.0:8080 \
    DATA_DIR=/data \
    WEB_DIR=/app/web
LABEL org.opencontainers.image.licenses=PolyForm-Noncommercial-1.0.0
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD wget -qO /dev/null "http://127.0.0.1:${ADDR##*:}/healthz" || exit 1
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
