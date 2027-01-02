CONTAINER_ENGINE ?= docker
CONTAINER_ENGINE_ARGS ?=
IMAGE ?= host-hive-builder:local
# PLATFORMS ?= linux/amd64 linux/arm64
PLATFORMS ?= linux/amd64
SAVE_IMAGE ?= 0
BUILD_TARGET ?= artifacts
BUILD_OUTPUT ?= dist
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# RPM versions cannot contain '-', so turn git describe output into a valid version.
RPM_VERSION ?= $(shell printf '%s' '$(VERSION)' | sed -e 's/^v//' -e 's/-/./g')
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
ARTIFACT_CONTAINER ?= host-hive-artifact
# swag CLI 版本必须与 go.mod 中的 github.com/swaggo/swag 保持一致，
# 否则生成的 docs.go 可能与运行时的 swag 库不兼容。
SWAG_VERSION ?= v1.16.6

.PHONY: build-image binary rpm package clean frontend frontend-check swagger

# 前端构建产物复制到 internal/server/web，供 Go 通过 embed.FS 嵌入。
frontend:
	cd frontend && npm ci
	cd frontend && npm run build
	rm -rf internal/server/web/assets
	cp -r frontend/dist/index.html frontend/dist/assets internal/server/web/

frontend-check:
	cd frontend && npm ci
	cd frontend && npm run check

# 从处理器注解重新生成 docs/docs.go 和 docs/swagger.json；生成结果需要一起提交。
# generalInfo 相对于第一个 --dir 解析，--parseInternal 用于解析 internal/ 下的处理器和模型。
swagger:
	go run github.com/swaggo/swag/cmd/swag@$(SWAG_VERSION) init \
		--dir ./internal/server,./internal/storage,./pkg/types \
		--generalInfo apidoc.go \
		--output docs \
		--outputTypes go,json \
		--parseInternal

build-image:
	@set -eu; for platform in $(PLATFORMS); do \
		arch=$${platform#linux/}; image=$(IMAGE)-$$arch; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) build --platform $$platform --pull=false -f Dockerfile.build --target builder \
			--build-arg VERSION=$(VERSION) --build-arg RPM_VERSION=$(RPM_VERSION) \
			--build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) \
			-t $$image .; \
	done

define export-artifacts
	@set -eu; \
	tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
		mkdir -p $(BUILD_OUTPUT); \
	for platform in $(PLATFORMS); do \
		arch=$${platform#linux/}; image=$(IMAGE)-$$arch; output=$$tmp/$$arch; \
		mkdir -p "$$output"; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) build --platform $$platform --pull=false -f Dockerfile.build --target $(BUILD_TARGET) \
			--build-arg VERSION=$(VERSION) --build-arg RPM_VERSION=$(RPM_VERSION) \
			--build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) \
			--output type=local,dest=$$output .; \
		if [ "$(SAVE_IMAGE)" = "1" ]; then \
			$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) build --platform $$platform --pull=false -f Dockerfile.build --target builder \
				--build-arg VERSION=$(VERSION) --build-arg RPM_VERSION=$(RPM_VERSION) \
				--build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) \
				-t $$image .; \
		fi; \
		rpmarch=x86_64; [ $$arch != arm64 ] || rpmarch=aarch64; \
		case "$(1)" in \
			binary) cp "$$output/host-hive" "$(BUILD_OUTPUT)/host-hive-$$arch" ;; \
			rpm) \
				cp "$$output/host-hive-server-$(RPM_VERSION)-1.$$rpmarch.rpm" $(BUILD_OUTPUT)/; \
				cp "$$output/host-hive-agent-$(RPM_VERSION)-1.$$rpmarch.rpm" $(BUILD_OUTPUT)/ ;; \
			package) \
				cp "$$output/host-hive" "$(BUILD_OUTPUT)/host-hive-$$arch"; \
				cp "$$output/host-hive-server-$(RPM_VERSION)-1.$$rpmarch.rpm" $(BUILD_OUTPUT)/; \
				cp "$$output/host-hive-agent-$(RPM_VERSION)-1.$$rpmarch.rpm" $(BUILD_OUTPUT)/ ;; \
			*) echo "unknown artifact set: $(1)" >&2; exit 1 ;; \
		esac; \
	done
endef

binary:
	$(call export-artifacts,binary)

rpm:
	$(call export-artifacts,rpm)

package:
	$(call export-artifacts,package)

clean:
	$(RM) -r dist
