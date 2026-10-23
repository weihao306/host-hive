CONTAINER_ENGINE ?= docker
CONTAINER_ENGINE_ARGS ?=
IMAGE ?= host-hive-builder:local
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# RPM versions cannot contain '-', so turn git describe output into a valid version.
RPM_VERSION ?= $(shell printf '%s' '$(VERSION)' | sed -e 's/^v//' -e 's/-/./g')
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
ARTIFACT_CONTAINER ?= host-hive-artifact

.PHONY: build-image binary rpm agent-rpm package clean

build-image:
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) build -f Dockerfile.build --target builder \
		--build-arg VERSION=$(VERSION) --build-arg RPM_VERSION=$(RPM_VERSION) \
		--build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) \
		-t $(IMAGE) .

binary: build-image
	mkdir -p dist
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) create --name $(ARTIFACT_CONTAINER) $(IMAGE)
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $(ARTIFACT_CONTAINER):/out/host-hive dist/host-hive
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) rm $(ARTIFACT_CONTAINER)

rpm: build-image
	mkdir -p dist
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) create --name $(ARTIFACT_CONTAINER) $(IMAGE)
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $(ARTIFACT_CONTAINER):/out/host-hive-$(RPM_VERSION)-1.x86_64.rpm dist/
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) rm $(ARTIFACT_CONTAINER)

agent-rpm: build-image
	mkdir -p dist
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) create --name $(ARTIFACT_CONTAINER) $(IMAGE)
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $(ARTIFACT_CONTAINER):/out/host-hive-agent-$(RPM_VERSION)-1.x86_64.rpm dist/
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) rm $(ARTIFACT_CONTAINER)

package: build-image
	mkdir -p dist
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) create --name $(ARTIFACT_CONTAINER) $(IMAGE)
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $(ARTIFACT_CONTAINER):/out/host-hive dist/host-hive
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $(ARTIFACT_CONTAINER):/out/host-hive-$(RPM_VERSION)-1.x86_64.rpm dist/
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) cp $(ARTIFACT_CONTAINER):/out/host-hive-agent-$(RPM_VERSION)-1.x86_64.rpm dist/
	$(CONTAINER_ENGINE) $(CONTAINER_ENGINE_ARGS) rm $(ARTIFACT_CONTAINER)

clean:
	$(RM) -r dist
