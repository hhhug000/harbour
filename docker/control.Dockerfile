FROM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/harbour ./cmd/harbour \
 && for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do \
      os=${target%/*} arch=${target#*/}; \
      CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags="-s -w -X main.version=$VERSION" \
        -o /out/cli/harbour-$os-$arch$([ $os = windows ] && echo .exe) ./cmd/harbour-cli || exit 1; \
    done

FROM alpine:3.23
RUN apk add --no-cache ca-certificates git \
 && adduser -D -u 10001 harbour \
 && install -d -o harbour -g harbour /data
COPY --from=build /out/harbour /usr/local/bin/harbour
COPY --from=build /out/cli /usr/local/share/harbour/cli
ENV HARBOUR_CLI_DIR=/usr/local/share/harbour/cli
USER harbour
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/harbour"]
CMD ["serve"]
