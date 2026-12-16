# ─── BUILDER STAGE ───────────────────────────────────────────────────────────────
FROM golang:1.26.12-alpine@sha256:b82b693a5d1505a9addd21e8ffdd78df3911b2d2189f355418aa5cd13f3a7031 AS builder

ARG HEIMDALL_DIR=/var/lib/heimdall/
ENV HEIMDALL_DIR=${HEIMDALL_DIR}

RUN apk add --no-cache build-base git linux-headers

WORKDIR ${HEIMDALL_DIR}

COPY go.mod go.sum ./

RUN --mount=type=ssh \
    --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .

RUN --mount=type=ssh \
    --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    make build

# ─── RUNTIME STAGE ────────────────────────────────────────────────────────────────
FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2

ARG HEIMDALL_DIR=/var/lib/heimdall/
ENV HEIMDALL_DIR=${HEIMDALL_DIR}

RUN apk add --no-cache bash ca-certificates && \
    mkdir -p ${HEIMDALL_DIR}

WORKDIR ${HEIMDALL_DIR}

COPY --from=builder ${HEIMDALL_DIR}/build/heimdalld /usr/local/bin/heimdalld

EXPOSE 1317 26656 26657

ENTRYPOINT ["/usr/local/bin/heimdalld"]
