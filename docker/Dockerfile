# syntax=docker/dockerfile:1
FROM golang:1.26-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations

RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate

FROM alpine:3.20 AS api
RUN apk add --no-cache ca-certificates && \
    adduser -D -u 1000 waybill
COPY --from=build /out/api /usr/local/bin/api
USER waybill
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/api"]

FROM alpine:3.20 AS worker
RUN apk add --no-cache ca-certificates && \
    adduser -D -u 1000 waybill
COPY --from=build /out/worker /usr/local/bin/worker
USER waybill
ENTRYPOINT ["/usr/local/bin/worker"]

FROM alpine:3.20 AS migrate
RUN apk add --no-cache ca-certificates
COPY --from=build /out/migrate /usr/local/bin/migrate
ENTRYPOINT ["/usr/local/bin/migrate"]
