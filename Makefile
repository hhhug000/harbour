VERSION ?= dev
IMAGE   ?= ghcr.io/hhhug000/harbour

.PHONY: test images control router agent
test:
	scripts/test.sh

images: control router agent

control router agent:
	docker build --build-arg VERSION=$(VERSION) -f docker/$@.Dockerfile -t $(IMAGE)-$@:$(VERSION) .
