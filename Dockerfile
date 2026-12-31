# syntax=docker/dockerfile:1
# 本地可从源码构建。Actions 在运行器上编译并选择 prebuilt，只向打包阶段提供产物。
ARG ARTIFACTS=compiled
FROM golang:1.27-alpine AS go
ENV CGO_ENABLED=0 GOARCH=amd64 GOOS=linux
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

FROM go AS compiled
RUN --mount=type=bind,target=/src --mount=type=cache,target=/root/.cache/go-build \
    sh scripts/build-images.sh /out

FROM scratch AS prebuilt
COPY dist/devhub dist/devhub-vm dist/devhub-worker dist/devhub-worker.exe /out/

FROM ${ARTIFACTS} AS binaries

# 手动导出客户端或来宾 Worker 时不编译控制中心。
FROM go AS cli-build
RUN --mount=type=bind,target=/src --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/devhubctl ./cmd/devhubctl

FROM scratch AS cli
COPY --from=cli-build /out/devhubctl /

FROM go AS worker-build
RUN --mount=type=bind,target=/src --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/devhub-worker ./cmd/worker && \
    GOOS=windows go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/devhub-worker.exe ./cmd/worker

FROM scratch AS workers
COPY --from=worker-build /out/devhub-worker /out/devhub-worker.exe /

# HTTP 入口只需要静态程序和运行服务的 Unix 套接字。
FROM scratch AS server
COPY --link --from=binaries /out/devhub /devhub
ENV DEVHUB_LISTEN=0.0.0.0:8080 DEVHUB_RUNTIME_SOCKET=/run/devhub/runtime.sock
ENTRYPOINT ["/devhub"]
CMD ["serve"]

# 运行服务、附加节点和虚拟机承载容器复用同一镜像。
# Debian 只用于解析软件依赖。发布层不携带包管理器、Shell、其他架构的固件和构建缓存。
FROM debian:trixie-slim AS vm-tools
RUN <<'SH'
set -eu
apt-get update
apt-get install -y --no-install-recommends qemu-system-x86 qemu-utils ovmf swtpm xorriso ca-certificates
mkdir -p /rootfs
tools="/usr/bin/qemu-system-x86_64 /usr/bin/qemu-img /usr/bin/swtpm /usr/bin/xorriso"
# 按原路径复制解释器和动态库。解引用符号链接，避免把整套系统库带进镜像。
ldd $tools | awk '/=> \// {print $3} /^[[:space:]]*\/.*ld-linux/ {print $1}' | sort -u > /libs
set -- $tools $(cat /libs) \
    /usr/share/seabios/bios-256k.bin /usr/share/seabios/vgabios-stdvga.bin \
    /usr/share/qemu/kvmvapic.bin /usr/share/qemu/*-e1000e.rom \
    /usr/share/OVMF/OVMF_CODE_4M.fd /usr/share/OVMF/OVMF_VARS_4M.fd \
    /usr/share/OVMF/OVMF_CODE_4M.ms.fd /usr/share/OVMF/OVMF_VARS_4M.ms.fd
cp -L --parents "$@" /etc/ssl/certs/ca-certificates.crt /rootfs
# 只保留实际使用的包的版权声明及其引用的公共许可证。
dpkg-query -S $(realpath "$@") > /owners
for package in ca-certificates $(cut -d: -f1 /owners | sort -u); do
    cp -L --parents "/usr/share/doc/$package/copyright" /rootfs
done
cp -L --parents /usr/share/common-licenses/* /rootfs
SH

FROM scratch AS runtime
COPY --link --from=vm-tools /rootfs/ /
COPY --link --from=binaries /out/devhub /devhub
COPY --link --from=binaries /out/devhub-vm /out/devhub-worker /out/devhub-worker.exe /
COPY --link templates/backend.yaml templates/desktop.yaml templates/linux.yaml /templates/
WORKDIR /data
ENV DEVHUB_LISTEN=0.0.0.0:8080 DEVHUB_RUNTIME_SOCKET=/run/devhub/runtime.sock \
    DEVHUB_DATA=/data DEVHUB_IMAGES=/images DEVHUB_TEMPLATES=/templates DEVHUB_WORKER=/devhub-worker
ENTRYPOINT ["/devhub"]
CMD ["runtime"]
