FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build

WORKDIR /src
COPY go.mod go.sum ./

COPY devtools/modbussim ./devtools/modbussim
RUN go build -o /out/modbussim ./devtools/modbussim

FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f

COPY --from=build /out/modbussim /usr/local/bin/modbussim

EXPOSE 5502
ENTRYPOINT ["modbussim"]
