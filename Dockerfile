# syntax=docker/dockerfile:1

# ---- build stage ----
# Builds a static, stripped binary for the target platform (multi-arch aware).
FROM golang:1.21-alpine AS build
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/openai-glm .

# ---- runtime stage ----
# distroless/static: ~2MB, no shell, ships a non-root user (UID 65532).
FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.title="openai-glm" \
      org.opencontainers.image.description="OpenAI-compatible proxy for z.ai GLM models" \
      org.opencontainers.image.source="https://github.com/skolkin-worker/openai-glm" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/openai-glm /openai-glm
USER nonroot:nonroot
EXPOSE 8787
ENTRYPOINT ["/openai-glm"]
