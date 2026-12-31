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
  # 两个目标都复用主程序层，运行镜像还可复用系统依赖层。
  cache-from = ["type=registry,ref=ghcr.io/${REPOSITORY}-runtime:latest"]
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
  # 缓存随运行镜像一起发布，无需额外上传构建缓存。
  cache-to = ["type=inline"]
}
