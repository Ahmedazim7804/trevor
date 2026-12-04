FROM golang:1-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY migrations migrations
COPY templates templates
COPY static static
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /trevor . && mkdir /data

FROM gcr.io/distroless/static:nonroot
COPY --from=build /trevor /trevor
COPY --from=build --chown=65532:65532 /data /data
ENTRYPOINT ["/trevor"]
