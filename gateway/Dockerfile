# 1.25 to match gateway/go.mod's `go 1.25.0` and every other service's
# image. On 1.23 this still built, but only because the Go toolchain
# silently downloads the newer one a go.mod demands — a network fetch on
# every image build, and a build that breaks the moment that fetch can't
# happen.
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY proto/gen/go ./proto/gen/go
COPY pkg/authn ./pkg/authn
COPY pkg/health ./pkg/health
COPY pkg/svcauth ./pkg/svcauth
COPY pkg/tracing ./pkg/tracing
COPY gateway ./gateway
WORKDIR /src/gateway
RUN go build -o /out/server .

FROM alpine:3.22
COPY --from=build /out/server /server
# Unprivileged: the binary writes nothing to disk. OpenShift swaps in a
# random UID from the project range anyway; this keeps compose non-root too.
USER 65532:0
EXPOSE 8080
CMD ["/server"]
