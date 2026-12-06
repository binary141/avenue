# Keep in sync with the go directive in go.mod (the source of truth).
ARG GO_VERSION=1.26.1
FROM golang:${GO_VERSION}-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./

RUN go mod download

COPY . .

FROM builder AS image

RUN CGO_ENABLED=0 GOOS=linux go build -tags prod -o /app/api ./

FROM alpine:latest AS final

WORKDIR /app
COPY --from=image /app/api /app/api

# Install su-exec for dropping privileges
RUN apk add --no-cache su-exec

# Copy the entrypoint script
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

# Create a non-root user and group
RUN addgroup -S app && adduser -S app -G app

ENTRYPOINT ["/entrypoint.sh"]

CMD ["/app/api"]
