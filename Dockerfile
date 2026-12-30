FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go schema.sql ./
COPY web ./web
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /boxer-index .
FROM alpine:3.22 AS runtime
# Apply available Alpine security fixes, including packages from the base image.
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates chromium
COPY --from=build /boxer-index /usr/local/bin/boxer-index
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s --retries=3 CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/boxer-index"]
