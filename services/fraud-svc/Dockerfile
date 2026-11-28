FROM golang:1.25-alpine AS build
WORKDIR /src
COPY proto/gen/go ./proto/gen/go
COPY pkg/pgha ./pkg/pgha
COPY pkg/svcauth ./pkg/svcauth
COPY pkg/tracing ./pkg/tracing
COPY services/fraud-svc ./services/fraud-svc
WORKDIR /src/services/fraud-svc
RUN go build -o /out/server .

FROM alpine:latest
COPY --from=build /out/server /server
EXPOSE 8085
EXPOSE 9085
CMD ["/server"]
