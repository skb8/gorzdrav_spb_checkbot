FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod *.go ./
RUN CGO_ENABLED=0 go build -trimpath -o /checkbot .

FROM alpine:3.23
RUN apk add --no-cache ca-certificates && mkdir /data && chown 10001:10001 /data
COPY --from=build /checkbot /usr/local/bin/checkbot
WORKDIR /data
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/checkbot", "/config.json"]
