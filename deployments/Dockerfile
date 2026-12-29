# Go cross-compiles, so the build stage always runs on the builder's own platform.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY dashboard dashboard
COPY examples examples
ARG TARGETOS TARGETARCH VERSION
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X github.com/jana-han/MCPHub-MCP-Server-Registry/internal/version.release=$VERSION" \
    -o /out/ ./cmd/mcphub ./examples/demo-server
RUN mkdir /out/data
COPY LICENSE NOTICE /out/

FROM gcr.io/distroless/static-debian12:nonroot AS demo-server
COPY --from=build /out/demo-server /out/LICENSE /out/NOTICE /
ENV DEMO_ADDR=:9000
ENTRYPOINT ["/demo-server"]

FROM gcr.io/distroless/static-debian12:nonroot AS mcphub
COPY --from=build /out/mcphub /out/LICENSE /out/NOTICE /
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV MCPHUB_ADDR=:8080 MCPHUB_DB=/data/mcphub.db
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/mcphub"]
