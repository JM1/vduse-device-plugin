# Variables
PROJECT_NAME := vduse-device-plugin
IMAGE_TAG := latest
REGISTRY := docker.io
NAMESPACE := kube-system

# Internal registry variables (for KinD)
INTERNAL_REGISTRY := localhost:5000

# Device plugin variables
DEVICE_PLUGIN_BINARY_NAME := vduse-device-plugin
DEVICE_PLUGIN_IMAGE_NAME := vduse-device-plugin
DEVICE_PLUGIN_CMD_DIR := cmd/$(DEVICE_PLUGIN_BINARY_NAME)

# Labeler variables
LABELER_BINARY_NAME := vduse-labeler
LABELER_IMAGE_NAME := vduse-labeler
LABELER_CMD_DIR := cmd/$(LABELER_BINARY_NAME)

# OVS variables
OVS_IMAGE_NAME := vduse-ovs

# Go related variables
GOCMD := go
GOBUILD := $(GOCMD) build
GOMOD := $(GOCMD) mod
GOTEST := $(GOCMD) test
GOGET := $(GOCMD) get
GOCLEAN := $(GOCMD) clean
GOINSTALL := $(GOCMD) install
GOVET := $(GOCMD) vet
GOFMT := gofmt

# Build related variables
BUILD_DIR := build
PKG_DIR := pkg
DEPLOYMENT_DIR := deployments

# Container runtime related variables
DOCKER := podman
DOCKER_BUILD_ARGS := --no-cache
DOCKER_RUN_ARGS := --rm

# Kubernetes related variables
KUBECTL := kubectl

# Build flags
VERSION := 1.0.0
BUILD_TIME := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
COMMIT_HASH := $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
LDFLAGS := -ldflags "-X main.Version=$(VERSION) -X main.BuildTime=$(BUILD_TIME) -X main.CommitHash=$(COMMIT_HASH) -w -s"

# Default target
.PHONY: all
all: clean vendor fmt vet test-unit build

# Help target
.PHONY: help
help: ## Display this help message
	@echo "VDUSE Device Plugin - Available Make Targets"
	@echo "============================================"
	@echo ""
	@echo "Build & Test Targets:"
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {if ($$1 !~ /^kind-/) printf "  %-30s %s\n", $$1, $$2}' $(MAKEFILE_LIST) | grep -E "(build|test|clean|fmt|vet|deps|lint)"
	@echo ""
	@echo "Container & Deployment Targets:"
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {if ($$1 !~ /^kind-/) printf "  %-30s %s\n", $$1, $$2}' $(MAKEFILE_LIST) | grep -E "(container|deploy|undeploy|install|release)"
	@echo ""
	@echo "Development & Debug Targets:"
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {if ($$1 !~ /^kind-/) printf "  %-30s %s\n", $$1, $$2}' $(MAKEFILE_LIST) | grep -E "(dev|debug|status|logs|version|check)"
	@echo ""
	@echo "KinD (Kubernetes in Docker) Targets:"
	@awk 'BEGIN {FS = ":.*?## "} /^kind-[a-zA-Z_-]+:.*?## / {printf "  %-30s %s\n", $$1, $$2}' $(MAKEFILE_LIST)
	@echo ""
	@echo "Quick Start:"
	@echo "  make all                       # Build, test, and create binaries"
	@echo "  make kind-deploy-standard      # Create KinD cluster and deploy with OVS"
	@echo "  make kind-deploy-internal      # Create KinD cluster with internal registry"
	@echo "  make kind-cleanup-all          # Clean up all KinD resources"

# Clean target for device plugin
.PHONY: clean-device-plugin
clean-device-plugin: ## Clean device plugin build artifacts
	@echo "Cleaning device plugin build artifacts..."
	$(GOCLEAN)
	rm -f $(BUILD_DIR)/$(DEVICE_PLUGIN_BINARY_NAME)*
	$(DOCKER) rmi $(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG) 2>/dev/null || true

# Clean target for labeler
.PHONY: clean-labeler
clean-labeler: ## Clean labeler build artifacts
	@echo "Cleaning labeler build artifacts..."
	rm -f $(BUILD_DIR)/$(LABELER_BINARY_NAME)*
	$(DOCKER) rmi $(LABELER_IMAGE_NAME):$(IMAGE_TAG) 2>/dev/null || true

# Clean target for OVS
.PHONY: clean-ovs
clean-ovs: ## Clean OVS build artifacts
	@echo "Cleaning OVS build artifacts..."
	$(DOCKER) rmi $(OVS_IMAGE_NAME):$(IMAGE_TAG) 2>/dev/null || true

# Clean target for all components
.PHONY: clean
clean: clean-device-plugin clean-labeler clean-ovs ## Clean all build artifacts
	@echo "Removing build directory..."
	rmdir $(BUILD_DIR) 2>/dev/null || true

# Format target
.PHONY: fmt
fmt: ## Format Go code
	@echo "Formatting Go code..."
	$(GOFMT) -s -w .

# Vet target
.PHONY: vet
vet: ## Run go vet
	@echo "Running go vet..."
	$(GOVET) ./...

# Test target for device plugin
.PHONY: test-device-plugin
test-device-plugin: ## Run device plugin tests
	@echo "Running device plugin tests..."
	$(GOTEST) -mod=vendor -v -race -coverprofile=device-plugin-coverage.out ./pkg/deviceplugin/...

# Test target for labeler  
.PHONY: test-labeler
test-labeler: ## Run labeler tests
	@echo "Running labeler tests..."
	$(GOTEST) -mod=vendor -v -race -coverprofile=labeler-coverage.out ./pkg/webhook/...

# Test target for all components
.PHONY: test
test: ## Run all tests
	@echo "Running all tests..."
	$(GOTEST) -mod=vendor -v -race -coverprofile=coverage.out ./...

# Test with coverage report
.PHONY: test-coverage
test-coverage: test ## Run tests with coverage report
	@echo "Generating coverage report..."
	$(GOCMD) tool cover -html=coverage.out -o coverage.html
    @echo "Coverage report generated: coverage.html"

# Test with coverage report for device plugin
.PHONY: test-coverage-device-plugin
test-coverage-device-plugin: test-device-plugin ## Run device plugin tests with coverage report
	@echo "Generating device plugin coverage report..."
	$(GOCMD) tool cover -html=device-plugin-coverage.out -o device-plugin-coverage.html
	@echo "Device plugin coverage report generated: device-plugin-coverage.html"

# Test with coverage report for labeler
.PHONY: test-coverage-labeler
test-coverage-labeler: test-labeler ## Run labeler tests with coverage report
	@echo "Generating labeler coverage report..."
	$(GOCMD) tool cover -html=labeler-coverage.out -o labeler-coverage.html
	@echo "Labeler coverage report generated: labeler-coverage.html"

# Run tests without race detection (faster)
.PHONY: test-fast
test-fast: ## Run tests without race detection
	@echo "Running tests (fast mode)..."
	$(GOTEST) -mod=vendor -v ./...

# Run tests with verbose output and race detection
.PHONY: test-verbose
test-verbose: ## Run tests with verbose output
	@echo "Running tests with verbose output..."
	$(GOTEST) -mod=vendor -v -race -count=1 ./...

# Run specific test pattern
.PHONY: test-pattern
test-pattern: ## Run tests matching pattern (usage: make test-pattern PATTERN=TestName)
	@echo "Running tests matching pattern: $(PATTERN)"
	$(GOTEST) -mod=vendor -v -run="$(PATTERN)" ./...

# Run only unit tests (skip integration tests)
.PHONY: test-unit
test-unit: ## Run only unit tests (skip integration/OVS tests)
	@echo "Running unit tests..."
	$(GOTEST) -mod=vendor -v -race -short ./...

# Run tests and generate coverage report
.PHONY: test-coverage-report
test-coverage-report: ## Generate detailed coverage report
	@echo "Generating detailed coverage report..."
	$(GOTEST) -mod=vendor -v -race -coverprofile=coverage.out -covermode=atomic ./...
	$(GOCMD) tool cover -html=coverage.out -o coverage.html
	$(GOCMD) tool cover -func=coverage.out
	@echo "Coverage report generated: coverage.html"

# Benchmark tests
.PHONY: test-bench
test-bench: ## Run benchmark tests
	@echo "Running benchmark tests..."
	$(GOTEST) -mod=vendor -bench=. -benchmem ./...

# Run tests continuously (watch mode)
.PHONY: test-watch
test-watch: ## Run tests in watch mode (requires entr)
	@echo "Running tests in watch mode..."
	@which entr > /dev/null || (echo "entr not installed. Install with: apt-get install entr" && exit 1)
	find . -name "*.go" | entr -c make test-fast

# Vendor targets
.PHONY: vendor
vendor: ## Vendor dependencies
	@echo "Vendoring dependencies..."
	$(GOMOD) vendor
	@echo "Dependencies vendored successfully"

.PHONY: vendor-check
vendor-check: ## Check if vendor directory is up to date
	@echo "Checking vendor directory..."
	$(GOMOD) vendor
	@if ! git diff --exit-code vendor/; then \
		echo "Vendor directory is out of date. Run 'make vendor' to update."; \
		exit 1; \
	fi
	@echo "Vendor directory is up to date"

# Dependencies target
.PHONY: deps
deps: ## Install and vendor dependencies
	@echo "Installing and vendoring dependencies..."
	$(GOMOD) tidy
	$(GOMOD) vendor

# Build target for device plugin
.PHONY: build-device-plugin
build-device-plugin: ## Build the device plugin binary
	@echo "Building $(DEVICE_PLUGIN_BINARY_NAME)..."
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GOBUILD) -mod=vendor $(LDFLAGS) -a -installsuffix cgo -o $(BUILD_DIR)/$(DEVICE_PLUGIN_BINARY_NAME) ./$(DEVICE_PLUGIN_CMD_DIR)

# Build target for all components
.PHONY: build
build: build-device-plugin build-labeler ## Build all binaries

# Build device plugin for multiple architectures
.PHONY: build-multi-device-plugin
build-multi-device-plugin: ## Build device plugin for multiple architectures
	@echo "Building $(DEVICE_PLUGIN_BINARY_NAME) for multiple architectures..."
	mkdir -p $(BUILD_DIR)
	# Linux AMD64
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GOBUILD) -mod=vendor $(LDFLAGS) -a -installsuffix cgo -o $(BUILD_DIR)/$(DEVICE_PLUGIN_BINARY_NAME)-linux-amd64 ./$(DEVICE_PLUGIN_CMD_DIR)
	# Linux ARM64
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GOBUILD) -mod=vendor $(LDFLAGS) -a -installsuffix cgo -o $(BUILD_DIR)/$(DEVICE_PLUGIN_BINARY_NAME)-linux-arm64 ./$(DEVICE_PLUGIN_CMD_DIR)

# Build labeler for multiple architectures
.PHONY: build-multi-labeler
build-multi-labeler: ## Build labeler for multiple architectures
	@echo "Building $(LABELER_BINARY_NAME) for multiple architectures..."
	mkdir -p $(BUILD_DIR)
	# Linux AMD64
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GOBUILD) -mod=vendor $(LDFLAGS) -a -installsuffix cgo -o $(BUILD_DIR)/$(LABELER_BINARY_NAME)-linux-amd64 ./$(LABELER_CMD_DIR)
	# Linux ARM64
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GOBUILD) -mod=vendor $(LDFLAGS) -a -installsuffix cgo -o $(BUILD_DIR)/$(LABELER_BINARY_NAME)-linux-arm64 ./$(LABELER_CMD_DIR)

# Build for multiple architectures (all components)
.PHONY: build-multi
build-multi: build-multi-device-plugin build-multi-labeler ## Build all components for multiple architectures

# Container build target for device plugin
.PHONY: container-build-device-plugin
container-build-device-plugin: ## Build container image for device plugin
	@echo "Building container image for $(DEVICE_PLUGIN_IMAGE_NAME)..."
	$(DOCKER) build $(DOCKER_BUILD_ARGS) -t $(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG) -f $(DEPLOYMENT_DIR)/Dockerfile.device-plugin .

# Container push target for device plugin
.PHONY: container-push-device-plugin
container-push-device-plugin: | container-build-device-plugin ## Push container image for device plugin (build first if needed)
	@echo "Pushing container image for $(DEVICE_PLUGIN_IMAGE_NAME)..."
	$(DOCKER) tag $(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG) $(REGISTRY)/$(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG)
	$(DOCKER) push $(REGISTRY)/$(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG)

# Container build target for OVS
.PHONY: container-build-ovs
container-build-ovs: ## Build container image for OVS
	@echo "Building container image for $(OVS_IMAGE_NAME)..."
	$(DOCKER) build $(DOCKER_BUILD_ARGS) -t $(OVS_IMAGE_NAME):$(IMAGE_TAG) -f $(DEPLOYMENT_DIR)/Dockerfile.ovs .

# Container push target for OVS
.PHONY: container-push-ovs
container-push-ovs: | container-build-ovs ## Push container image for OVS (build first if needed)
	@echo "Pushing container image for $(OVS_IMAGE_NAME)..."
	$(DOCKER) tag $(OVS_IMAGE_NAME):$(IMAGE_TAG) $(REGISTRY)/$(OVS_IMAGE_NAME):$(IMAGE_TAG)
	$(DOCKER) push $(REGISTRY)/$(OVS_IMAGE_NAME):$(IMAGE_TAG)

# Container build target for all components
.PHONY: container-build
container-build: container-build-device-plugin container-build-labeler container-build-ovs ## Build container images for all components

# Container push target for all components
.PHONY: container-push
container-push: container-push-device-plugin container-push-labeler container-push-ovs ## Build and push container images for all components

# Install target
.PHONY: install
install: build ## Install the binary
	@echo "Installing $(DEVICE_PLUGIN_BINARY_NAME)..."
	sudo cp $(BUILD_DIR)/$(DEVICE_PLUGIN_BINARY_NAME) /usr/local/bin/

# Kubernetes deployment targets for device plugin
.PHONY: deploy-device-plugin
deploy-device-plugin: ## Deploy device plugin to Kubernetes
	@echo "Deploying device plugin to Kubernetes..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/device-plugin.yaml

.PHONY: undeploy-device-plugin
undeploy-device-plugin: ## Remove device plugin from Kubernetes
	@echo "Removing device plugin from Kubernetes..."
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/device-plugin.yaml --ignore-not-found=true

# Kubernetes deployment targets for all components
.PHONY: deploy
deploy: deploy-device-plugin deploy-labeler ## Deploy all components to Kubernetes

.PHONY: undeploy
undeploy: undeploy-device-plugin undeploy-labeler ## Remove all components from Kubernetes

.PHONY: deploy-example
deploy-example: ## Deploy example pod
	@echo "Deploying example pod..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/kind-example-pod.yaml

.PHONY: undeploy-example
undeploy-example: ## Remove example pod
	@echo "Removing example pod..."
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/kind-example-pod.yaml --ignore-not-found=true

# KinD-related targets have been moved to docs/kind/Makefile
# Use: make -C docs/kind <target> for kind-specific operations

# Status targets
.PHONY: status
status: ## Check deployment status
	@echo "Checking deployment status..."
	$(KUBECTL) get pods -n $(NAMESPACE) -l app=$(PROJECT_NAME)
	@echo ""
	$(KUBECTL) get daemonset -n $(NAMESPACE) $(PROJECT_NAME) || echo "DaemonSet not found"

.PHONY: logs
logs: ## Show logs from device plugin pods
	@echo "Showing logs from device plugin pods..."
	$(KUBECTL) logs -n $(NAMESPACE) -l app=$(PROJECT_NAME) --tail=50

.PHONY: logs-follow
logs-follow: ## Follow logs from device plugin pods
	@echo "Following logs from device plugin pods..."
	$(KUBECTL) logs -n $(NAMESPACE) -l app=$(PROJECT_NAME) -f

# Development targets
.PHONY: dev-run
dev-run: build ## Run the binary locally (requires root)
	@echo "Running $(DEVICE_PLUGIN_BINARY_NAME) locally..."
	sudo $(BUILD_DIR)/$(DEVICE_PLUGIN_BINARY_NAME) --log-level=debug

.PHONY: dev-test-devices
dev-test-devices: ## Test device discovery locally
	@echo "Testing device discovery..."
	@echo "VDUSE devices:"
	@ls -la /dev/vduse/ 2>/dev/null || echo "No VDUSE directory found"
	@echo ""
	@echo "vDPA devices:"
	@ls -la /sys/class/vdpa/ 2>/dev/null || echo "No vDPA class directory found"
	@echo ""
	@echo "Virtio devices:"
	@ls -la /sys/class/virtio/ 2>/dev/null | head -5 || echo "No virtio class directory found"

# Debug targets
.PHONY: debug-pod
debug-pod: ## Create a debug pod to inspect the environment
	@echo "Creating debug pod..."
	@cat <<EOF | $(KUBECTL) apply -f -
	apiVersion: v1
	kind: Pod
	metadata:
	  name: vduse-debug
	  namespace: default
	spec:
	  containers:
	  - name: debug
	    image: fedora:rawhide
	    command: ["/bin/sleep", "3600"]
	    securityContext:
	      privileged: true
	    volumeMounts:
	    - name: dev
	      mountPath: /dev
	    - name: sys
	      mountPath: /sys
	      readOnly: true
	  volumes:
	  - name: dev
	    hostPath:
	      path: /dev
	  - name: sys
	    hostPath:
	      path: /sys
	  restartPolicy: Never
	EOF
	@echo "Debug pod created. Use: kubectl exec -it vduse-debug -- /bin/bash"

.PHONY: cleanup-debug
cleanup-debug: ## Remove debug pod
	$(KUBECTL) delete pod vduse-debug --ignore-not-found=true

# Lint targets (requires golangci-lint)
.PHONY: lint
lint: ## Run golangci-lint
	@which golangci-lint > /dev/null || (echo "golangci-lint not installed" && exit 1)
	golangci-lint run

# Check if required tools are available
.PHONY: check-tools
check-tools: ## Check if required tools are available
	@echo "Checking required tools..."
	@which $(GOCMD) > /dev/null || (echo "Go not installed" && exit 1)
	@which $(DOCKER) > /dev/null || (echo "Podman not installed" && exit 1)
	@which $(KUBECTL) > /dev/null || (echo "kubectl not installed" && exit 1)
	@echo "All required tools are available"

# Release targets
.PHONY: release
release: clean fmt vet test build-multi container-build-device-plugin ## Prepare a release
	@echo "Release preparation complete"
	@echo "Binary built for linux/amd64 and linux/arm64"
	@echo "Container image built: $(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG)"

# Version target
.PHONY: version
version: ## Show version information
	@echo "Project: $(PROJECT_NAME)"
	@echo "Version: $(VERSION)"
	@echo "Build Time: $(BUILD_TIME)"
	@echo "Commit Hash: $(COMMIT_HASH)"

# VDUSE Labeling Admission Controller targets

.PHONY: build-labeler
build-labeler: ## Build the VDUSE labeling admission controller binary
	@echo "Building $(LABELER_BINARY_NAME)..."
	$(GOBUILD) -mod=vendor $(LDFLAGS) -o $(BUILD_DIR)/$(LABELER_BINARY_NAME) ./$(LABELER_CMD_DIR)
	@echo "Binary built: $(BUILD_DIR)/$(LABELER_BINARY_NAME)"

.PHONY: container-build-labeler
container-build-labeler: ## Build container image for the VDUSE labeling admission controller
	@echo "Building container image for $(LABELER_IMAGE_NAME)..."
	$(DOCKER) build $(DOCKER_BUILD_ARGS) \
		-f $(DEPLOYMENT_DIR)/Dockerfile.labeler \
		-t $(LABELER_IMAGE_NAME):$(IMAGE_TAG) \
		.
	@echo "Container image built: $(LABELER_IMAGE_NAME):$(IMAGE_TAG)"

.PHONY: container-push-labeler
container-push-labeler: | container-build-labeler ## Push container image for the VDUSE labeling admission controller (build first if needed)
	@echo "Pushing container image $(LABELER_IMAGE_NAME)..."
	$(DOCKER) tag $(LABELER_IMAGE_NAME):$(IMAGE_TAG) $(REGISTRY)/$(LABELER_IMAGE_NAME):$(IMAGE_TAG)
	$(DOCKER) push $(REGISTRY)/$(LABELER_IMAGE_NAME):$(IMAGE_TAG)
	@echo "Container image pushed: $(REGISTRY)/$(LABELER_IMAGE_NAME):$(IMAGE_TAG)"

.PHONY: deploy-labeler
deploy-labeler: ## Deploy the VDUSE labeling admission controller to Kubernetes
	@echo "Deploying $(LABELER_BINARY_NAME) to Kubernetes..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/labeler.yaml
	@echo "Waiting for deployment to be ready..."
	$(KUBECTL) rollout status deployment/$(LABELER_BINARY_NAME) -n vduse-system --timeout=300s

.PHONY: generate-webhook-certs-only
generate-webhook-certs-only: ## Generate TLS certificates for the webhook (without restart)
	@echo "Ensuring vduse-system namespace exists..."
	$(KUBECTL) create namespace vduse-system --dry-run=client -o yaml | $(KUBECTL) apply -f -
	@echo "Generating webhook certificates..."
	./scripts/generate-webhook-certs.sh

.PHONY: generate-webhook-certs
generate-webhook-certs: generate-webhook-certs-only ## Generate TLS certificates for the webhook and restart labeler
	@echo "Restarting labeler deployment to pick up new certificates..."
	@if $(KUBECTL) get deployment $(LABELER_BINARY_NAME) -n vduse-system >/dev/null 2>&1; then \
		$(KUBECTL) rollout restart deployment/$(LABELER_BINARY_NAME) -n vduse-system; \
		echo "Waiting for labeler deployment to be ready..."; \
		$(KUBECTL) rollout status deployment/$(LABELER_BINARY_NAME) -n vduse-system --timeout=300s; \
	else \
		echo "Labeler deployment not found, skipping restart"; \
	fi

.PHONY: undeploy-labeler
undeploy-labeler: ## Remove the VDUSE labeling admission controller from Kubernetes
	@echo "Removing $(LABELER_BINARY_NAME) from Kubernetes..."
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/labeler.yaml --ignore-not-found=true



# Build everything for device plugin
.PHONY: all-device-plugin
all-device-plugin: build-device-plugin container-build-device-plugin ## Build everything for the VDUSE device plugin

.PHONY: all-labeler
all-labeler: build-labeler container-build-labeler ## Build everything for the VDUSE labeling admission controller

# Build everything for OVS
.PHONY: all-ovs
all-ovs: container-build-ovs ## Build everything for the OVS image

# Build everything for all components
.PHONY: all-containers
all-containers: all-device-plugin all-labeler all-ovs ## Build everything for all components


.PHONY: deploy-complete
deploy-complete: deploy deploy-labeler generate-webhook-certs ## Deploy both device plugin and admission controller

.PHONY: undeploy-complete
undeploy-complete: undeploy undeploy-labeler ## Remove both device plugin and admission controller



# ============================================================================
# KinD (Kubernetes in Docker) Targets
# ============================================================================
# These targets provide KinD-specific deployment and testing functionality
# All KinD targets are prefixed with 'kind-' for easy identification
# ============================================================================

# ============================================================================
# KinD OpenVSwitch targets
# ============================================================================

.PHONY: kind-deploy-ovs
kind-deploy-ovs: ## Deploy containerized OpenVSwitch DaemonSet in KinD
	@echo "Deploying OpenVSwitch DaemonSet..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/kind-ovs-daemonset.yaml

.PHONY: kind-deploy-ovs-internal
kind-deploy-ovs-internal: ## Deploy OpenVSwitch DaemonSet using internal registry in KinD
	@echo "Deploying OpenVSwitch DaemonSet with internal registry..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/kind-ovs-daemonset-internal.yaml

.PHONY: kind-undeploy-ovs
kind-undeploy-ovs: ## Remove OpenVSwitch DaemonSet from KinD
	@echo "Removing OpenVSwitch DaemonSet..."
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/kind-ovs-daemonset.yaml --ignore-not-found=true

.PHONY: kind-undeploy-ovs-internal
kind-undeploy-ovs-internal: ## Remove OpenVSwitch DaemonSet (internal registry version) from KinD
	@echo "Removing OpenVSwitch DaemonSet (internal registry)..."
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/kind-ovs-daemonset-internal.yaml --ignore-not-found=true

.PHONY: kind-ovs-status
kind-ovs-status: ## Check OpenVSwitch DaemonSet status in KinD
	@echo "=== OpenVSwitch DaemonSet Status ==="
	$(KUBECTL) get pods -n kube-system -l app=openvswitch
	@echo ""
	@echo "=== OVS Bridge Status ==="
	$(KUBECTL) exec -n kube-system -l app=openvswitch -c ovs-bridge-setup -- ovs-vsctl list-br 2>/dev/null || echo "Failed to list bridges"

.PHONY: kind-ovs-logs
kind-ovs-logs: ## Show OpenVSwitch container logs in KinD
	@echo "=== OVS Database Server Logs ==="
	$(KUBECTL) logs -n kube-system -l app=openvswitch -c ovsdb-server --tail=20
	@echo ""
	@echo "=== OVS VSwitchd Logs ==="
	$(KUBECTL) logs -n kube-system -l app=openvswitch -c ovs-vswitchd --tail=20
	@echo ""
	@echo "=== OVS Bridge Setup Logs ==="
	$(KUBECTL) logs -n kube-system -l app=openvswitch -c ovs-bridge-setup --tail=20

.PHONY: kind-ovs-restart
kind-ovs-restart: ## Restart OpenVSwitch DaemonSet in KinD
	@echo "Restarting OpenVSwitch DaemonSet..."
	$(KUBECTL) rollout restart daemonset/openvswitch -n kube-system
	$(KUBECTL) rollout status daemonset/openvswitch -n kube-system

.PHONY: kind-deploy-ovs-example
kind-deploy-ovs-example: kind-deploy-ovs ## Deploy OVS example pod in KinD (requires OVS DaemonSet)
	@echo "Deploying OVS example pod..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/kind-ovs-example-pod.yaml

.PHONY: kind-undeploy-ovs-example
kind-undeploy-ovs-example: ## Remove OVS example pod from KinD
	@echo "Removing OVS example pod..."
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/kind-ovs-example-pod.yaml --ignore-not-found=true

# ============================================================================
# KinD complete deployment targets with OVS
# ============================================================================

.PHONY: kind-deploy-complete-with-ovs
kind-deploy-complete-with-ovs: kind-deploy-ovs ## Deploy OpenVSwitch, device plugin, and admission controller in KinD
	@echo "Deploying complete stack with OVS..."
	$(MAKE) deploy-complete
	@echo "Complete deployment with OVS finished"

.PHONY: kind-undeploy-complete-with-ovs
kind-undeploy-complete-with-ovs: ## Remove all components including OpenVSwitch from KinD
	@echo "Removing complete stack including OVS..."
	$(MAKE) undeploy-complete
	$(MAKE) kind-undeploy-ovs
	@echo "Complete undeployment finished"

# ============================================================================
# KinD Cluster Setup targets
# ============================================================================

.PHONY: kind-setup
kind-setup: ## Create standard KinD cluster
	@echo "Creating standard kind cluster..."
	@if ! command -v kind >/dev/null 2>&1; then \
		echo "Error: kind not found. Please install kind first."; \
		exit 1; \
	fi
	@# Create cluster (only if it doesn't already exist)
	@if ! kind get clusters | grep -q "^vduse-cluster$$"; then \
		echo "Creating kind cluster..."; \
		kind create cluster --config=$(DEPLOYMENT_DIR)/kind-config.yaml; \
	else \
		echo "Kind cluster 'vduse-cluster' already exists, skipping creation"; \
	fi
	@echo "Standard kind cluster ready"

.PHONY: kind-cleanup
kind-cleanup: ## Delete KinD cluster
	@echo "Deleting kind cluster..."
	kind delete cluster --name vduse-cluster
	@echo "Kind cluster deleted"

# ============================================================================
# KinD Internal Registry Targets
# ============================================================================

.PHONY: kind-setup-internal-registry
kind-setup-internal-registry: ## Deploy internal registry pod inside KinD cluster
	@echo "Setting up internal registry inside cluster..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/kind-internal-registry.yaml
	@echo "Waiting for registry to be ready..."
	$(KUBECTL) wait --for=condition=Available deployment/internal-registry -n registry-system --timeout=120s
	@echo "Internal registry deployed successfully"
	@echo "Registry access from host: $(INTERNAL_REGISTRY) (via KinD port mapping)"
	@echo "Registry NodePort inside cluster: 30500"

.PHONY: kind-setup-internal
kind-setup-internal: ## Create KinD cluster configured for internal registry
	@echo "Creating kind cluster with internal registry support..."
	@if ! command -v kind >/dev/null 2>&1; then \
		echo "Error: kind not found. Please install kind first."; \
		exit 1; \
	fi
	@# Create cluster (only if it doesn't already exist)
	@if ! kind get clusters | grep -q "^vduse-cluster$$"; then \
		echo "Creating kind cluster with internal registry support..."; \
		kind create cluster --config=$(DEPLOYMENT_DIR)/kind-config-internal.yaml; \
	else \
		echo "Kind cluster 'vduse-cluster' already exists, skipping creation"; \
	fi
	@echo "Kind cluster ready with internal registry support"

.PHONY: kind-build-for-internal-registry
kind-build-for-internal-registry: ## Build images and prepare for KinD internal registry
	@echo "Building images for internal registry..."
	$(MAKE) container-build
	@echo "Tagging images for internal registry..."
	$(DOCKER) tag $(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG) $(INTERNAL_REGISTRY)/$(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG)
	$(DOCKER) tag $(LABELER_IMAGE_NAME):$(IMAGE_TAG) $(INTERNAL_REGISTRY)/$(LABELER_IMAGE_NAME):$(IMAGE_TAG)
	$(DOCKER) tag $(OVS_IMAGE_NAME):$(IMAGE_TAG) $(INTERNAL_REGISTRY)/$(OVS_IMAGE_NAME):$(IMAGE_TAG)
	@echo "Images tagged for internal registry"

.PHONY: kind-push-to-internal-registry
kind-push-to-internal-registry: kind-build-for-internal-registry ## Push images to KinD internal registry
	@echo "Pushing images to internal registry..."
	$(DOCKER) push --tls-verify=false $(INTERNAL_REGISTRY)/$(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG)
	$(DOCKER) push --tls-verify=false $(INTERNAL_REGISTRY)/$(LABELER_IMAGE_NAME):$(IMAGE_TAG)
	$(DOCKER) push --tls-verify=false $(INTERNAL_REGISTRY)/$(OVS_IMAGE_NAME):$(IMAGE_TAG)
	@echo "Images pushed to internal registry"

.PHONY: kind-deploy-with-internal-registry
kind-deploy-with-internal-registry: ## Deploy OVS (infrastructure first), then device plugin and labeler using KinD internal registry
	@echo "Deploying components with internal registry..."
	@echo "Creating vduse-system namespace..."
	$(KUBECTL) create namespace vduse-system --dry-run=client -o yaml | $(KUBECTL) apply -f -
	@echo "Deploying OpenVSwitch DaemonSet with internal registry (infrastructure first)..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/kind-ovs-daemonset-internal.yaml
	@echo "Deploying VDUSE device plugin..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/kind-device-plugin-internal.yaml
	@echo "Deploying webhook with placeholder certificates..."
	$(KUBECTL) apply -f $(DEPLOYMENT_DIR)/kind-labeler-internal.yaml
	@echo "Generating and updating webhook certificates..."
	scripts/generate-webhook-certs.sh
	@echo "Restarting labeler deployment to pick up new certificates..."
	$(KUBECTL) rollout restart deployment/$(LABELER_BINARY_NAME) -n vduse-system
	@echo "Waiting for deployments to be ready..."
	@echo "Waiting for OpenVSwitch DaemonSet to be available..."
	$(KUBECTL) rollout status daemonset/openvswitch -n kube-system --timeout=120s
	@echo "Waiting for OpenVSwitch pods to be ready..."
	$(KUBECTL) wait --for=condition=Ready pods -l app=openvswitch -n kube-system --timeout=120s
	@echo "Waiting for VDUSE device plugin DaemonSet to be available..."
	$(KUBECTL) rollout status daemonset/vduse-device-plugin -n kube-system --timeout=120s
	@echo "Waiting for VDUSE device plugin pods to be ready..."
	$(KUBECTL) wait --for=condition=Ready pods -l app=vduse-device-plugin -n kube-system --timeout=120s
	@echo "Waiting for VDUSE labeler deployment to be available..."
	$(KUBECTL) wait --for=condition=Available deployment/vduse-labeler -n vduse-system --timeout=120s
	@echo "Deployment complete with internal registry"

.PHONY: kind-complete-internal-setup
kind-complete-internal-setup: kind-setup-internal kind-setup-internal-registry kind-push-to-internal-registry kind-deploy-with-internal-registry ## Complete KinD setup with internal registry
	@echo "=== Internal Registry Setup Complete ==="
	@echo "Cluster: vduse-cluster"
	@echo "Registry access from host: $(INTERNAL_REGISTRY)"
	@echo "Registry NodePort inside cluster: 30500"
	@echo ""
	@echo "Components deployed:"
	$(KUBECTL) get pods -n registry-system -l app=internal-registry
	$(KUBECTL) get pods -n kube-system -l app=vduse-device-plugin
	$(KUBECTL) get pods -n vduse-system -l app=vduse-labeler
	@echo ""
	@echo "Verify device plugin registration:"
	@$(KUBECTL) describe nodes | grep vduse.com/device || echo "No VDUSE resources found (expected if no devices available)"

.PHONY: kind-registry-status
kind-registry-status: ## Check KinD internal registry status and contents
	@echo "=== Internal Registry Status ==="
	$(KUBECTL) get pods -n registry-system -l app=internal-registry
	@echo ""
	@echo "=== Registry Contents ==="
	@# Check if we can access the registry
	@if $(KUBECTL) get svc -n registry-system internal-registry-nodeport >/dev/null 2>&1; then \
		echo "Checking registry contents via host port mapping..."; \
		curl -s http://$(INTERNAL_REGISTRY)/v2/_catalog 2>/dev/null | jq . 2>/dev/null || \
		echo "Registry catalog: $(curl -s http://$(INTERNAL_REGISTRY)/v2/_catalog 2>/dev/null || echo 'Registry not accessible via host port')"; \
	else \
		echo "Registry NodePort service not found"; \
	fi

.PHONY: kind-registry-logs
kind-registry-logs: ## Show KinD internal registry logs
	@echo "=== Internal Registry Logs ==="
	$(KUBECTL) logs -n registry-system -l app=internal-registry --tail=50

.PHONY: kind-cleanup-internal-registry
kind-cleanup-internal-registry: ## Remove KinD internal registry and associated resources
	@echo "Cleaning up internal registry..."
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/kind-internal-registry.yaml --ignore-not-found=true
	$(KUBECTL) delete namespace registry-system --ignore-not-found=true
	@echo "Internal registry cleanup complete"

.PHONY: kind-undeploy-internal
kind-undeploy-internal: ## Remove all components deployed with KinD internal registry
	@echo "Removing components deployed with internal registry..."
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/kind-device-plugin-internal.yaml --ignore-not-found=true
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/kind-labeler-internal.yaml --ignore-not-found=true
	$(KUBECTL) delete -f $(DEPLOYMENT_DIR)/kind-ovs-daemonset-internal.yaml --ignore-not-found=true
	$(MAKE) kind-cleanup-internal-registry
	@echo "All internal registry components removed"

.PHONY: kind-cleanup-internal
kind-cleanup-internal: ## Delete KinD cluster and clean up internal registry files
	@echo "Deleting kind cluster..."
	kind delete cluster --name vduse-cluster
	@echo "Kind cluster deleted"

# ============================================================================
# KinD Development workflow targets
# ============================================================================

.PHONY: kind-rebuild-and-deploy-internal
kind-rebuild-and-deploy-internal: ## Rebuild images and redeploy to KinD internal registry
	@echo "Rebuilding and redeploying to internal registry..."
	$(MAKE) kind-push-to-internal-registry
	@echo "Restarting deployments to pull new images..."
	$(KUBECTL) rollout restart deployment/vduse-labeler -n vduse-system
	$(KUBECTL) rollout restart daemonset/vduse-device-plugin -n kube-system
	@echo "Waiting for rollout to complete..."
	$(KUBECTL) rollout status deployment/vduse-labeler -n vduse-system --timeout=120s
	$(KUBECTL) rollout status daemonset/vduse-device-plugin -n kube-system --timeout=120s
	@echo "Rebuild and redeploy complete"

.PHONY: kind-dev-cycle-internal
kind-dev-cycle-internal: ## Quick development cycle for KinD: build, push, restart
	@echo "Quick development cycle with internal registry..."
	$(MAKE) kind-build-for-internal-registry
	@echo "Pushing images to internal registry..."
	$(DOCKER) push --tls-verify=false $(INTERNAL_REGISTRY)/$(DEVICE_PLUGIN_IMAGE_NAME):$(IMAGE_TAG)
	$(DOCKER) push --tls-verify=false $(INTERNAL_REGISTRY)/$(LABELER_IMAGE_NAME):$(IMAGE_TAG)
	@# Force restart to pull new images
	$(KUBECTL) patch daemonset vduse-device-plugin -n kube-system -p '{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"'$(shell date -Iseconds)'"}}}}}'
	$(KUBECTL) patch deployment vduse-labeler -n vduse-system -p '{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"'$(shell date -Iseconds)'"}}}}}'
	$(KUBECTL) patch daemonset openvswitch -n kube-system -p '{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"'$(shell date -Iseconds)'"}}}}}'
	@echo "Development cycle complete"

# ============================================================================
# KinD Convenience targets
# ============================================================================

.PHONY: kind-status
kind-status: kind-ovs-status kind-registry-status ## Check status of all KinD-related components
	@echo ""
	@echo "=== Device Plugin Status ==="
	$(KUBECTL) get pods -n kube-system -l app=vduse-device-plugin
	@echo ""
	@echo "=== Webhook Status ==="
	$(KUBECTL) get pods -n vduse-system -l app=vduse-labeler

.PHONY: kind-logs
kind-logs: kind-ovs-logs kind-registry-logs ## Show logs from all KinD-related components
	@echo ""
	@echo "=== Device Plugin Logs ==="
	$(KUBECTL) logs -n kube-system -l app=vduse-device-plugin --tail=20
	@echo ""
	@echo "=== Webhook Logs ==="
	$(KUBECTL) logs -n vduse-system -l app=vduse-labeler --tail=20

.PHONY: kind-deploy-standard
kind-deploy-standard: kind-setup kind-deploy-ovs ## Deploy standard KinD cluster with OVS
	@echo "Deploying standard setup..."
	$(MAKE) deploy-complete
	@echo "Standard deployment complete"

.PHONY: kind-deploy-internal
kind-deploy-internal: kind-complete-internal-setup ## Deploy complete KinD internal registry setup
	@echo "Internal registry deployment complete"

.PHONY: kind-cleanup-all
kind-cleanup-all: kind-undeploy-complete-with-ovs kind-undeploy-internal kind-cleanup-internal ## Clean up everything in KinD
	@echo "Complete cleanup finished" 