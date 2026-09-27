FROM golang:1.25-alpine AS builder

ARG SERVICE

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN test -n "${SERVICE}" \
    && test -d "./cmd/${SERVICE}" \
    && CGO_ENABLED=0 GOOS=linux go build \
        -trimpath \
        -ldflags="-s -w" \
        -o /out/app \
        "./cmd/${SERVICE}"

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S -G app app

COPY --from=builder /out/app /app

USER app

EXPOSE 8080

ENTRYPOINT ["/app"]
