FROM golang:1.26.1-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./

RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -tags prod -o /app/api ./

# Pinned to the same Alpine release as the golang builder image; bump together.
FROM alpine:3.23 AS final

WORKDIR /app
COPY --from=builder /app/api /app/api

# Install su-exec for dropping privileges
RUN apk add --no-cache su-exec

# Copy the entrypoint script, which chowns the uploads dir and drops to
# PUID:PGID (default 1000:1000) before starting the app.
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

ENTRYPOINT ["/entrypoint.sh"]

CMD ["/app/api"]
