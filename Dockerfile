FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
ARG GO_MODULE_PROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GO_MODULE_PROXY}
RUN go mod download
COPY *.go ./
COPY internal/ internal/
COPY web/ web/
COPY panel/ panel/
ARG TARGETOS=linux
ARG TARGETARCH
RUN go vet -mod=readonly ./... && go test -mod=readonly -count=1 ./... && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o /out/zashhub .

FROM scratch
COPY --from=build /out/zashhub /zashhub
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY licenses/ /licenses/
ENV DATA_DIR=/data LISTEN=:8080
EXPOSE 8080
USER 1000:1000
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 CMD ["/zashhub","-healthcheck"]
ENTRYPOINT ["/zashhub"]
