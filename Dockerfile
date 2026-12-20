# syntax=docker/dockerfile:1

# ---- build stage ----
FROM golang:1.27-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=v2.0.0
ARG COMMIT=""
ARG DATE=""
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags "-s -w \
      -X github.com/lunalully/gospider-2026/pkg/version.Version=${VERSION} \
      -X github.com/lunalully/gospider-2026/pkg/version.Commit=${COMMIT} \
      -X github.com/lunalully/gospider-2026/pkg/version.Date=${DATE}" \
    -o /out/gospider ./cmd/gospider

# ---- runtime stage ----
FROM alpine:3.22
RUN apk add --no-cache ca-certificates \
    && adduser -D -H -u 10001 gospider
COPY --from=build /out/gospider /usr/local/bin/gospider
USER gospider
WORKDIR /home/gospider
ENTRYPOINT ["gospider"]
