FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/harbour-agent ./cmd/harbourd

# Runs as root because it owns the Docker socket, which is root-equivalent anyway.
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/harbour-agent /harbour-agent
ENTRYPOINT ["/harbour-agent"]
