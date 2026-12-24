# syntax=docker/dockerfile:1.7
FROM node:26-alpine AS web
WORKDIR /src/web
RUN corepack enable && corepack prepare pnpm@10.14.0 --activate
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.27-alpine AS build
WORKDIR /src
ARG VERSION=dev
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/out ./internal/webui/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/h6n ./cmd/h6n

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/h6n /h6n
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/h6n"]
CMD ["serve"]
