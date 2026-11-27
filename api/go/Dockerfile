FROM golang:1.27.3-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/qdt-rmm-api ./cmd/api \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/qdt-rmm-bootstrap ./cmd/bootstrap \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/qdt-rmm-jobs ./cmd/scheduled-jobs \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/legacy-reports ./cmd/legacy-reports \
 && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/qdt-backup-monitor ./cmd/backup-monitor

FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S qdt-rmm && adduser -S -G qdt-rmm qdt-rmm
WORKDIR /app
RUN mkdir -p /app/nats-config /opt/tactical/reporting/assets /app/service-desk-settings \
 && chmod 0700 /app/service-desk-settings \
 && chown qdt-rmm:qdt-rmm /app/nats-config /opt/tactical/reporting/assets /app/service-desk-settings
COPY --from=build /out/ /app/
COPY LICENSE.md /app/LICENSE.md
USER qdt-rmm
EXPOSE 8080
CMD ["/app/qdt-rmm-api"]
