CONTAINER_ENGINE ?= docker
CONTAINER_ENGINE_ARGS ?=
IMAGE ?= host-hive-builder:local
PLATFORMS ?= linux/amd64 linux/arm64
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# RPM versions cannot contain '-', so turn git describe output into a valid version.
RPM_VERSION ?= $(shell printf '%s' '$(VERSION)' | sed -e 's/^v//' -e 's/-/./g')
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
ARTIFACT_CONTAINER ?= host-hive-artifact

.PHONY: build-image binary rpm agent-rpm package clean

build-image:
	@set -eu; for platform in $(PLATFORMS); do \
		arch=$${platform#linux/}; image=$(IMAGE)-$$arch; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) build --platform $$platform --pull=false -f Dockerfile.build --target builder \
			--build-arg VERSION=$(VERSION) --build-arg RPM_VERSION=$(RPM_VERSION) \
			--build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) \
			-t $$image .; \
	done

binary: build-image
	mkdir -p dist
	@set -eu; for arch in amd64 arm64; do \
		name=$(ARTIFACT_CONTAINER)-$$arch; image=$(IMAGE)-$$arch; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) create --name $$name $$image; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $$name:/out/host-hive dist/host-hive-$$arch; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) rm $$name; \
	done

rpm: build-image
	mkdir -p dist
	@set -eu; for arch in amd64 arm64; do \
		name=$(ARTIFACT_CONTAINER)-$$arch; image=$(IMAGE)-$$arch; rpmarch=x86_64; \
		[ $$arch != arm64 ] || rpmarch=aarch64; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) create --name $$name $$image; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $$name:/out/host-hive-server-$(RPM_VERSION)-1.$$rpmarch.rpm dist/; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) rm $$name; \
	done

agent-rpm: build-image
	mkdir -p dist
	@set -eu; for arch in amd64 arm64; do \
		name=$(ARTIFACT_CONTAINER)-$$arch; image=$(IMAGE)-$$arch; rpmarch=x86_64; \
		[ $$arch != arm64 ] || rpmarch=aarch64; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) create --name $$name $$image; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $$name:/out/host-hive-agent-$(RPM_VERSION)-1.$$rpmarch.rpm dist/; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) rm $$name; \
	done

package: build-image
	mkdir -p dist
	@set -eu; for arch in amd64 arm64; do \
		name=$(ARTIFACT_CONTAINER)-$$arch; image=$(IMAGE)-$$arch; rpmarch=x86_64; \
		[ $$arch != arm64 ] || rpmarch=aarch64; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) create --name $$name $$image; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $$name:/out/host-hive dist/host-hive-$$arch; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $$name:/out/host-hive-server-$(RPM_VERSION)-1.$$rpmarch.rpm dist/; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $$name:/out/host-hive-agent-$(RPM_VERSION)-1.$$rpmarch.rpm dist/; \
		$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) rm $$name; \
	done

clean:
	$(RM) -r dist
