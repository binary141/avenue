# Frontend build. Built here so `docker build .` works without a host-side
# `npm run build-prod`. The Node range matches package.json "engines".
FROM node:26-alpine AS ui

WORKDIR /ui

COPY package.json package-lock.json ./
RUN npm ci

COPY . .
# The release workflow passes the git tag (e.g. v1.2.3). Vite inlines
# VITE_APP_VERSION at build time, so the UI shows the version it was built from.
# Declared after npm ci so changing the version doesn't reinstall dependencies.
ARG VERSION=dev
ENV VITE_APP_VERSION=${VERSION}
RUN npm run build-prod

# Go build with the frontend embedded (the "prod" build tag).
FROM golang:alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./

RUN go mod download

COPY . .
COPY --from=ui /ui/dist ./dist

RUN CGO_ENABLED=0 GOOS=linux go build -tags prod -o /app/api ./

FROM alpine:latest AS final

WORKDIR /app
COPY --from=builder /app/api /app/api

# Relative UPLOAD_DIR defaults would resolve under /app, which the service
# user can't write to. Point at the directory the entrypoint prepares.
ENV UPLOAD_DIR=/avenue/uploads

# Install su-exec for dropping privileges
RUN apk add --no-cache su-exec

# Copy the entrypoint script, which chowns the uploads dir and drops to
# PUID:PGID (default 1000:1000) before starting the app.
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

EXPOSE 8080

ENTRYPOINT ["/entrypoint.sh"]

CMD ["/app/api"]
