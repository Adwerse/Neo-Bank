FROM golang:1.25-alpine AS build
WORKDIR /src
COPY proto/gen/go ./proto/gen/go
COPY pkg/iban ./pkg/iban
COPY pkg/authn ./pkg/authn
COPY pkg/outbox ./pkg/outbox
COPY pkg/pgha ./pkg/pgha
COPY pkg/svcauth ./pkg/svcauth
COPY pkg/tracing ./pkg/tracing
COPY services/accounts-svc ./services/accounts-svc
WORKDIR /src/services/accounts-svc
RUN go build -o /out/server .

FROM alpine:3.22
COPY --from=build /out/server /server
# Unprivileged: the binary writes nothing to disk. OpenShift swaps in a
# random UID from the project range anyway; this keeps compose non-root too.
USER 65532:0
EXPOSE 8082
EXPOSE 9082
CMD ["/server"]
