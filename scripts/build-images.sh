#!/bin/sh
# 在 Actions 和本地 Docker 构建中使用同一组编译参数。输出目录只需包含四个程序。
set -eu
out=${1:-dist}
mkdir -p "$out"
export CGO_ENABLED=0 GOARCH=amd64
export GOFLAGS="-trimpath -buildvcs=false"
GOOS=linux go build -ldflags="-s -w" -o "$out/" . ./cmd/worker ./cmd/vm
mv "$out/worker" "$out/devhub-worker"
mv "$out/vm" "$out/devhub-vm"
GOOS=windows go build -ldflags="-s -w" -o "$out/devhub-worker.exe" ./cmd/worker
