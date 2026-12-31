FROM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/harbour ./cmd/harbour

FROM alpine:3.23
RUN apk add --no-cache ca-certificates git \
 && adduser -D -u 10001 harbour \
 && install -d -o harbour -g harbour /data
COPY --from=build /out/harbour /usr/local/bin/harbour
USER harbour
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/harbour"]
CMD ["serve"]
