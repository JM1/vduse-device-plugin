#!/bin/bash

# VDUSE Device Plugin - Internal Registry Demo Script
# This script demonstrates the complete workflow for using an internal registry with kind

set -e

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# Function to print colored output
print_step() {
    echo -e "${BLUE}[STEP]${NC} $1"
}

print_success() {
    echo -e "${GREEN}[SUCCESS]${NC} $1"
}

print_warning() {
    echo -e "${YELLOW}[WARNING]${NC} $1"
}

print_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

# Function to check prerequisites
check_prerequisites() {
    print_step "Checking prerequisites..."
    
    # Check if kind is installed
    if ! command -v kind &> /dev/null; then
        print_error "kind is not installed. Please install it first:"
        echo "  go install sigs.k8s.io/kind@latest"
        exit 1
    fi
    
    # Check if kubectl is installed
    if ! command -v kubectl &> /dev/null; then
        print_error "kubectl is not installed. Please install it first."
        exit 1
    fi
    
    # Check if podman is installed
    if ! command -v podman &> /dev/null; then
        print_error "podman is not installed. Please install it first."
        exit 1
    fi
    
    # Check if make is installed
    if ! command -v make &> /dev/null; then
        print_error "make is not installed. Please install it first."
        exit 1
    fi
    
    print_success "All prerequisites are installed"
}

# Function to clean up any existing setup
cleanup_existing() {
    print_step "Cleaning up any existing setup..."
    
    # Delete existing cluster if it exists
    if kind get clusters | grep -q "vduse-cluster"; then
        print_warning "Deleting existing kind cluster..."
        kind delete cluster --name vduse-cluster
    fi
    
    # Clean up any port forwarding processes
    pkill -f "kubectl port-forward.*registry" || true
    
    print_success "Cleanup complete"
}

# Function to show help
show_help() {
    cat << EOF
VDUSE Device Plugin - Internal Registry Demo

This script demonstrates the complete workflow for setting up and using
an internal container registry within a kind cluster for the VDUSE device plugin.

USAGE:
    $0 [OPTIONS]

OPTIONS:
    --help              Show this help message
    --cleanup-only      Only clean up existing setup and exit
    --no-cleanup        Skip initial cleanup
    --skip-build        Skip building container images
    --verbose           Enable verbose output

WORKFLOW:
    1. Check prerequisites (kind, kubectl, podman, make)
    2. Clean up any existing setup
    3. Create kind cluster with internal registry support
    4. Deploy internal registry pod
    5. Build and tag container images
    6. Push images to internal registry
    7. Deploy device plugin and webhook
    8. Show status and verify deployment
    9. Run example pod
    10. Show registry contents and logs

EXAMPLE:
    # Full demo
    $0
    
    # Clean up only
    $0 --cleanup-only
    
    # Skip build (if images already exist)
    $0 --skip-build

EOF
}

# Function to create and setup kind cluster
setup_cluster() {
    print_step "Setting up kind cluster with internal registry support..."
    
    cd "$PROJECT_ROOT"
    
    # Use makefile target
    make kind-setup-internal
    
    # Wait for cluster to be ready
    print_step "Waiting for cluster to be ready..."
    kubectl wait --for=condition=Ready nodes --all --timeout=300s
    
    print_success "Kind cluster is ready"
}

# Function to deploy internal registry
deploy_registry() {
    print_step "Deploying internal registry..."
    
    cd "$PROJECT_ROOT"
    make kind-setup-internal-registry
    
    print_success "Internal registry deployed"
}

# Function to build and push images
build_and_push_images() {
    if [ "$SKIP_BUILD" == "true" ]; then
        print_warning "Skipping image build as requested"
        return
    fi
    
    print_step "Building container images..."
    
    cd "$PROJECT_ROOT"
    
    # Build images
    make container-build
    
    # Tag for internal registry
    make kind-build-for-internal-registry
    
    # Push to internal registry
    make kind-push-to-internal-registry
    
    print_success "Images built and pushed to internal registry"
}

# Function to deploy components
deploy_components() {
    print_step "Deploying VDUSE device plugin and webhook..."
    
    cd "$PROJECT_ROOT"
    make kind-deploy-with-internal-registry
    
    print_success "Components deployed"
}

# Function to show status
show_status() {
    print_step "Showing deployment status..."
    
    echo ""
    echo "=== Cluster Info ==="
    kubectl cluster-info
    
    echo ""
    echo "=== Registry Status ==="
    kubectl get pods -n registry-system -l app=internal-registry
    
    echo ""
    echo "=== Device Plugin Status ==="
    kubectl get pods -n kube-system -l app=vduse-device-plugin
    
    echo ""
    echo "=== Webhook Status ==="
    kubectl get pods -n vduse-system -l app=vduse-labeler
    
    echo ""
    echo "=== Node Resources ==="
    kubectl describe nodes | grep -A 5 -B 5 "vduse.com/device" || echo "No VDUSE resources found (expected if no devices available)"
    
    echo ""
    make kind-registry-status
}

# Function to run example pod
run_example() {
    print_step "Running example pod..."
    
    # Create example pod that uses VDUSE resources
    cat << EOF | kubectl apply -f -
apiVersion: v1
kind: Pod
metadata:
  name: vduse-internal-registry-test
  namespace: default
  labels:
    demo: internal-registry
spec:
  containers:
  - name: test-container
    image: fedora:rawhide
    resources:
      limits:
        vduse.com/device: 1
      requests:
        vduse.com/device: 1
    securityContext:
      privileged: true
      capabilities:
        add:
        - SYS_ADMIN
    command:
    - /bin/bash
    - -c
    - |
      echo "=== VDUSE Internal Registry Demo ==="
      echo "Pod started at: \$(date)"
      echo ""
      echo "=== Environment Variables ==="
      env | grep VDUSE | sort || echo "No VDUSE environment variables found"
      echo ""
      echo "=== Available Devices ==="
      ls -la /dev/ | grep -E "(vduse|vdpa)" || echo "No VDUSE/vDPA devices found"
      echo ""
      echo "=== System Info ==="
      echo "Hostname: \$(hostname)"
      echo "Kernel: \$(uname -r)"
      echo "Distribution: \$(cat /etc/os-release | grep PRETTY_NAME)"
      echo ""
      echo "Demo pod running. Will sleep for 300 seconds..."
      sleep 300
  restartPolicy: Never
  nodeSelector:
    kubernetes.io/os: linux
EOF
    
    # Wait for pod to start
    print_step "Waiting for example pod to start..."
    kubectl wait --for=condition=PodReadyForStartStop pod/vduse-internal-registry-test --timeout=120s || true
    
    # Show pod logs
    echo ""
    echo "=== Example Pod Logs ==="
    kubectl logs vduse-internal-registry-test --tail=20 || echo "Pod not ready yet"
    
    print_success "Example pod created (check logs with: kubectl logs vduse-internal-registry-test)"
}

# Function to show registry contents
show_registry_info() {
    print_step "Showing registry information..."
    
    echo ""
    echo "=== Registry Logs ==="
    kubectl logs -n registry-system -l app=internal-registry --tail=10
    
    echo ""
    echo "=== Registry Access Information ==="
    echo "Internal cluster access: internal-registry.registry-system.svc.cluster.local:5000"
    echo "External access (NodePort): localhost:30500"
    echo ""
    echo "To access registry from host:"
    echo "  curl http://localhost:30500/v2/_catalog"
    echo ""
    echo "To push images manually:"
    echo "  podman tag myimage:tag localhost:30500/myimage:tag"
    echo "  podman push localhost:30500/myimage:tag"
}

# Function to show next steps
show_next_steps() {
    print_success "Internal registry demo completed!"
    
    cat << EOF

=== What was accomplished ===
✓ Created kind cluster with internal registry support
✓ Deployed internal registry pod
✓ Built and pushed VDUSE device plugin images
✓ Deployed device plugin and webhook
✓ Created example pod using VDUSE resources

=== Next Steps ===

1. Check device plugin status:
   kubectl get pods -n kube-system -l app=vduse-device-plugin
   kubectl logs -n kube-system -l app=vduse-device-plugin

2. Check webhook status:
   kubectl get pods -n vduse-system -l app=vduse-labeler
   kubectl logs -n vduse-system -l app=vduse-labeler

3. Monitor example pod:
   kubectl logs -f vduse-internal-registry-test

4. Access registry contents:
   curl http://localhost:30500/v2/_catalog

5. Development workflow:
   # Make code changes, then:
   make kind-dev-cycle-internal

6. Clean up when done:
   make kind-cleanup-internal

=== Registry Information ===
• Internal access: internal-registry.registry-system.svc.cluster.local:5000
• External access: localhost:30500
• Registry namespace: registry-system
• Storage: emptyDir (non-persistent)

=== Useful Commands ===
• Registry status: make kind-registry-status
• Registry logs: make kind-registry-logs
• Rebuild/redeploy: make kind-rebuild-and-deploy-internal
• Cleanup: make kind-undeploy-internal

EOF
}

# Parse command line arguments
CLEANUP_ONLY=false
NO_CLEANUP=false
SKIP_BUILD=false
VERBOSE=false

while [[ $# -gt 0 ]]; do
    case $1 in
        --help)
            show_help
            exit 0
            ;;
        --cleanup-only)
            CLEANUP_ONLY=true
            shift
            ;;
        --no-cleanup)
            NO_CLEANUP=true
            shift
            ;;
        --skip-build)
            SKIP_BUILD=true
            shift
            ;;
        --verbose)
            VERBOSE=true
            set -x
            shift
            ;;
        *)
            print_error "Unknown option: $1"
            show_help
            exit 1
            ;;
    esac
done

# Main execution
main() {
    echo "=== VDUSE Device Plugin - Internal Registry Demo ==="
    echo ""
    
    check_prerequisites
    
    if [ "$NO_CLEANUP" != "true" ]; then
        cleanup_existing
    fi
    
    if [ "$CLEANUP_ONLY" == "true" ]; then
        print_success "Cleanup completed. Exiting as requested."
        exit 0
    fi
    
    setup_cluster
    deploy_registry
    build_and_push_images
    deploy_components
    
    # Give things time to start up
    sleep 10
    
    show_status
    run_example
    show_registry_info
    show_next_steps
}

# Run main function
main "$@" 