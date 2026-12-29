FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY dashboard dashboard
COPY examples examples
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/mcphub ./examples/demo-server
RUN mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot AS demo-server
COPY --from=build /out/demo-server /demo-server
ENV DEMO_ADDR=:9000
ENTRYPOINT ["/demo-server"]

FROM gcr.io/distroless/static-debian12:nonroot AS mcphub
COPY --from=build /out/mcphub /mcphub
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV MCPHUB_ADDR=:8080 MCPHUB_DB=/data/mcphub.db
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/mcphub"]
