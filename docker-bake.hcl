# 两个发布目标并行打包，共用同一份 Go 产物。镜像前缀与 Compose 的默认值一致。
variable "REPOSITORY" {
  default = "kkqy/devhub"
}
variable "VERSION" {
  default = "latest"
}
variable "REVISION" {
  default = ""
}

group "default" {
  targets = ["server", "runtime"]
}

target "release" {
  context   = "."
  platforms = ["linux/amd64"]
  args      = { ARTIFACTS = "prebuilt" }
  labels = {
    "org.opencontainers.image.source"   = "https://github.com/${REPOSITORY}"
    "org.opencontainers.image.revision" = REVISION
  }
}

function "image_tags" {
  params = [image]
  result = REVISION == "" ? ["${image}:${VERSION}"] : ["${image}:${VERSION}", "${image}:sha-${REVISION}"]
}

target "server" {
  inherits = ["release"]
  target   = "server"
  tags     = image_tags("ghcr.io/${REPOSITORY}")
}

target "runtime" {
  inherits = ["release"]
  target   = "runtime"
  tags     = image_tags("ghcr.io/${REPOSITORY}-runtime")
  # 复用已发布的系统依赖层，无需再上传一份独立的镜像构建缓存。
  cache-from = ["type=registry,ref=ghcr.io/${REPOSITORY}-runtime:latest"]
  cache-to   = ["type=inline"]
}
