FROM golang:1.27-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0 TMPDIR=/src/.tmp GOTMPDIR=/src/.tmp GOCACHE=/src/.tmp/go-build
RUN mkdir -p /src/.tmp
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal/ ./internal/
COPY cmd/ ./cmd/
COPY web/ ./web/
RUN go build -trimpath -ldflags="-s -w" -o /out/devhub . && \
    go build -trimpath -ldflags="-s -w" -o /out/devhub-worker ./cmd/worker && \
    go build -trimpath -ldflags="-s -w" -o /out/devhub-vm ./cmd/vm

FROM build AS cli-build
RUN go build -trimpath -ldflags="-s -w" -o /out/devhubctl ./cmd/devhubctl

FROM scratch AS cli
COPY --from=cli-build /out/devhubctl /

FROM build AS guest-build
RUN GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/devhub-worker.exe ./cmd/worker

FROM scratch AS workers
COPY --from=guest-build /out/devhub-worker /out/devhub-worker.exe /

FROM docker:29-cli AS dockerclient

FROM debian:trixie-slim AS server
WORKDIR /data
COPY --from=build /out/devhub /devhub
ENTRYPOINT ["/devhub"]
CMD ["serve"]

FROM server AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends \
    qemu-system-x86 qemu-utils ovmf swtpm xorriso ca-certificates && apt-get clean
COPY --from=dockerclient /usr/local/bin/docker /usr/local/bin/docker
COPY --from=build /out/devhub-worker /out/devhub-vm /
COPY --from=guest-build /out/devhub-worker.exe /devhub-worker.exe
CMD ["runtime"]
