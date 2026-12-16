# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/stepci ./cmd/stepci

FROM alpine:3.21

RUN apk add --no-cache git ca-certificates

COPY --from=builder /out/stepci /usr/local/bin/stepci

WORKDIR /workspace
ENTRYPOINT ["stepci"]
