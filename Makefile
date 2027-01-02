KUSTOMIZE ?= kubectl kustomize
DOCKER ?= docker
DOCKERHUB_USER ?= vsam
K8S_NS ?= mcm
VERSION ?= $(shell git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo devel)
VERSION_FLAGS = -X github.com/vsamtuc/mcm/internal/version.buildVersion=$(VERSION)

K8S_CONTEXT ?= mcm

MIGRATE_DOCKERFILE ?= build/docker/Dockerfile.migrate
MIGRATE_IMAGE ?= $(DOCKERHUB_USER)/mcm-migrate:dev
MIGRATE_OVERLAY_DEV ?= deploy/kustomize/jobs/migrate/overlays/dev
MIGRATE_OVERLAY_PROD ?= deploy/kustomize/jobs/migrate/overlays/prod

.PHONY: dev-build dev-apply dev-diff prod-apply prod-diff migrate-build dev-migrate prod-migrate

all:
	@echo "Please specify a target. Available targets are:"
	@echo cli
	@echo test-e2e
	@echo dev-build
	@echo dev-apply
	@echo dev-diff
	@echo prod-apply
	@echo migrate-build
	@echo dev-migrate
	@echo prod-migrate

# Stream the exact local images even when Minikube has cached the dev tags.
.PHONY: minikube-load minikube-apply
minikube-load:
	$(DOCKER) save $(DOCKERHUB_USER)/mcm:dev $(MIGRATE_IMAGE) | minikube image load -

minikube-apply: minikube-load
	kubectl --context=$(K8S_CONTEXT) apply -k deploy/kustomize/overlays/dev

minikube-migrate:
	kubectl delete job/mcm-migrate -n $(K8S_NS) --ignore-not-found
	kubectl apply -k $(MIGRATE_OVERLAY_DEV)
	kubectl wait --for=condition=complete --timeout=120s -n $(K8S_NS) job/mcm-migrate

minikube-delete:
	kubectl delete -k deploy/kustomize/overlays/dev

dev-build: migrate-build
	$(DOCKER) build --build-arg VERSION="$(VERSION)" -t $(DOCKERHUB_USER)/mcm:dev -f build/docker/Dockerfile .

dev-apply:
	$(KUSTOMIZE) deploy/kustomize/overlays/dev | kubectl --context=$(K8S_CONTEXT) apply -n $(K8S_NS) -f -

dev-diff:
	$(KUSTOMIZE) deploy/kustomize/overlays/dev | kubectl --context=$(K8S_CONTEXT) diff -n $(K8S_NS) -f -

prod-apply:
	$(KUSTOMIZE) deploy/kustomize/overlays/prod | kubectl --context=$(K8S_CONTEXT) apply -n $(K8S_NS) -f -

migrate-build:
	$(DOCKER) build -t $(MIGRATE_IMAGE) -f $(MIGRATE_DOCKERFILE) .

dev-migrate:
	kubectl --context=$(K8S_CONTEXT) delete job/mcm-migrate -n $(K8S_NS) --ignore-not-found
	$(KUSTOMIZE) $(MIGRATE_OVERLAY_DEV) | kubectl --context=$(K8S_CONTEXT) apply -n $(K8S_NS) -f -
	kubectl --context=$(K8S_CONTEXT) wait --for=condition=complete --timeout=120s -n $(K8S_NS) job/mcm-migrate

prod-migrate:
	kubectl --context=$(K8S_CONTEXT) delete job/mcm-migrate -n $(K8S_NS) --ignore-not-found
	$(KUSTOMIZE) $(MIGRATE_OVERLAY_PROD) | kubectl --context=$(K8S_CONTEXT) apply -n $(K8S_NS) -f -
	kubectl --context=$(K8S_CONTEXT) wait --for=condition=complete --timeout=300s -n $(K8S_NS) job/mcm-migrate

.PHONY: cli
cli:
	go build -ldflags "$(VERSION_FLAGS)" -o bin/mcmctl ./cmd/mcmctl

.PHONY: openbao-install
BAO_STATE ?= $(HOME)/.mcm/openbao-$(K8S_CONTEXT)
openbao-install:
	./scripts/install-openbao.sh "$(K8S_CONTEXT)" "$(BAO_STATE)"

.PHONY: test-e2e
test-e2e: cli
	go test -count=1 -v -timeout=20m ./tests/e2e -run '^TestDeployedLifecycle$$' -args -deployed
