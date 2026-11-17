# The control plane image. Build from the repository root:
#   docker build -f deploy/control-plane/Dockerfile -t garth:$(go run ./cmd/garth version) .
FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /garth ./cmd/garth

# git and git-http-backend serve the project repositories.
FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends git ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /garth /usr/local/bin/garth
USER 1000
ENV HOME=/tmp
EXPOSE 8090 8091
ENTRYPOINT ["/usr/local/bin/garth"]
