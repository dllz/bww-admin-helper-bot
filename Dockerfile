# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/bww-admin-helper-bot ./cmd/bww-admin-helper-bot \
    && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/bww-admin-helper-bot /bww-admin-helper-bot
COPY --from=build --chown=65532:65532 /out/data /data
ENV DB_PATH=/data/bot.db
VOLUME /data
USER nonroot
ENTRYPOINT ["/bww-admin-helper-bot"]
