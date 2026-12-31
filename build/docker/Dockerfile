# build stage
FROM golang:1.25 AS build
WORKDIR /src
COPY . .
ARG VERSION=devel
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags "-X github.com/vsamtuc/mcm/internal/version.buildVersion=${VERSION}" \
    -o /out/mcm ./cmd/mcm

# run stage
FROM gcr.io/distroless/static
ARG VERSION=devel
LABEL org.opencontainers.image.version="${VERSION}"
COPY --from=build /out/mcm /mcm
EXPOSE 8080
ENTRYPOINT ["/mcm"]
