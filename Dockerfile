# Build stage. Pinned Go 1.26 to match go.mod requirements. No external
# deps, so go.sum is absent and `go mod download` is a no-op (kept for
# parity with sibling services).
FROM golang:1.26-alpine AS builder

WORKDIR /app

COPY go.mod ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /app/guardrails-webhook .

# Final stage. Alpine for shell debugging in dev; swap to distroless if
# operational posture later requires a smaller / shell-less image.
FROM alpine

WORKDIR /app

COPY --from=builder /app/guardrails-webhook /app/guardrails-webhook

EXPOSE 8000

ENTRYPOINT ["/app/guardrails-webhook"]
CMD ["--addr", ":8000"]
