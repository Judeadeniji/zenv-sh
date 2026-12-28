FROM golang:1.26.1-alpine AS builder

RUN apk add --no-cache git

WORKDIR /build

# Copy the workspace definition and every module file it references, for
# dependency caching. go.work.sum is gitignored and absent from a fresh
# clone, so it must not be copied; it is regenerated during the build.
COPY go.work ./
COPY amnesia/go.mod amnesia/go.sum ./amnesia/
COPY api/go.mod api/go.sum ./api/
COPY cli/go.mod cli/go.sum ./cli/
COPY sdk-go/go.mod sdk-go/go.sum ./sdk-go/

RUN cd api && go mod download

# Copy source.
COPY amnesia/ ./amnesia/
COPY api/ ./api/

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /zenv-api ./api/cmd/zenv-api

# ---

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata wget

WORKDIR /
COPY --from=builder /zenv-api /usr/local/bin/zenv-api

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/zenv-api"]
