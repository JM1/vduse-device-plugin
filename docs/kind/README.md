# KinD Setup Guide for VDUSE Device Plugin

This guide provides comprehensive instructions for setting up KinD (Kubernetes in Docker) using Podman on Fedora, building and deploying the VDUSE device plugin, deploying the webhook, and running example pods.

**Important**: KinD requires root privileges when using Podman. All KinD operations must be performed as root.

## Important System Configuration Before Starting KinD

### Hugepages allocation for OVS with DPDK

Open vSwitch with DPDK enabled requires hugepages for memory management. Allocate 512MB of hugepages before setting up the KinD cluster.

**For Fedora systems**, configure hugepages using kernel arguments:

```bash
# Add hugepages kernel arguments (512MB = 256 pages of 2MB each)
sudo grubby --update-kernel=ALL --args="hugepagesz=2M hugepages=256"

# Verify the configuration was added
sudo grubby --info=ALL | grep hugepages

# Reboot to apply the changes
sudo reboot
```

After reboot, verify hugepages allocation:
```bash
# Check that hugepages are allocated
grep HugePages /proc/meminfo

# Should show:
# HugePages_Total:     256
# HugePages_Free:      256
# HugePages_Rsvd:        0
# HugePages_Surp:        0
# Hugepagesize:       2048 kB

# Check hugepages mount point
mount | grep hugetlbfs
```

### Pod errors due to "too many open files"

This may be caused by running out of inotify resources. Resource limits are defined by `fs.inotify.max_user_watches` and `fs.inotify.max_user_instances` system variables. For example, in Ubuntu these default to 8192 and 128 respectively, which is not enough to create a cluster with many nodes.

To increase these limits temporarily run the following commands on the host:
```bash
sudo sysctl fs.inotify.max_user_watches=524288
sudo sysctl fs.inotify.max_user_instances=512
```

To make the changes persistent, edit the file `/etc/sysctl.conf` and add these lines:
```bash
fs.inotify.max_user_watches = 524288
fs.inotify.max_user_instances = 512
```

### SELinux Configuration for OVS and VDUSE

**Important**: SELinux can prevent OpenVSwitch and VDUSE operations, especially with DPDK support. Configure SELinux before setting up the KinD cluster.

**For most users (Fedora, Rocky Linux, CentOS Stream, etc.)**: Use Option 2 (permissive) or Option 3 (disable) below, as SELinux policies for OpenVSwitch are not available.

**For RHEL users**: Option 1 provides proper SELinux policies.

#### Option 1: Install SELinux Policies for OpenVSwitch (RHEL Only)

**⚠️ Important**: SELinux policies for OpenVSwitch are only available on Red Hat Enterprise Linux (RHEL). Other distributions do not provide these policies.

**For Red Hat Enterprise Linux (RHEL) systems only:**
```bash
# Install SELinux policy packages for OpenVSwitch (RHEL only)
sudo yum install -y openvswitch-selinux-extra-policy

# Verify SELinux policies are loaded
sudo semodule -l | grep openvswitch

# Check current SELinux status
getenforce
```

**For all other distributions (Fedora, Rocky Linux, CentOS Stream, etc.):**
The `openvswitch-selinux-extra-policy` package is not available. You must use Option 2 or Option 3 below.

#### Option 2: Set SELinux to Permissive Mode (Recommended for Non-RHEL Systems)

For most distributions where SELinux policies are not available:

```bash
# Set SELinux to permissive mode (logs violations but doesn't block)
sudo setenforce 0
sudo sed -i 's/^SELINUX=.*/SELINUX=permissive/' /etc/selinux/config

# Verify SELinux is in permissive mode
getenforce  # Should show "Permissive"
```

#### Option 3: Disable SELinux (Development/Testing Only)

**⚠️ Security Warning**: Only use this approach in isolated development environments.

**Note**: For most distributions (Fedora, Rocky Linux, CentOS Stream), this is an alternative since SELinux policies for OpenVSwitch are not available.

```bash
# Temporarily disable SELinux (until reboot)
sudo setenforce 0

# Permanently disable SELinux (requires reboot)
sudo sed -i 's/^SELINUX=.*/SELINUX=disabled/' /etc/selinux/config

# Verify SELinux status
getenforce  # Should show "Permissive" or "Disabled"
```

#### Troubleshooting SELinux Issues

If you experience containerized OVS issues:

```bash
# Check for SELinux denials
sudo ausearch -m avc -ts recent | grep -i "ovs\|dpdk\|vhost\|vduse"

# Check pod logs for permission denied errors
kubectl logs -n kube-system -l app=openvswitch
```

**Note on Distribution Differences:**
- **RHEL**: Has `openvswitch-selinux-extra-policy` package available
- **Fedora, Rocky Linux, CentOS Stream**: No SELinux policies available - must disable or use permissive mode

## Prerequisites for KinD Setup

### System Requirements
- Linux kernel 5.15+ with VDUSE support
- Kubernetes 1.20+
- Open vSwitch with DPDK support
- Fedora 42+ (required for Go 1.24)
- Podman 4.0+
- Go 1.24+
- Make
- Git
- Root access (required for KinD with Podman)



### Required Tools

**Note**: All required tools (`driverctl` and `vdpa`) are included in the device plugin container image and do not need to be installed on the host.

**Note**: OpenVSwitch will be deployed as a containerized DaemonSet within the Kubernetes cluster, eliminating the need for host-level OVS installation.

## Quick Decision Guide

Choose your setup path based on your goals:

| Your Goal | Recommended Path | Go to Section |
|-----------|------------------|---------------|
| **Production/Multi-cluster deployment** | Standard Setup with external registries | Section: "Building and Deploying" |  
| **Development/Testing/Local work** | Internal Registry Setup | Section: "KinD Setup with Internal Registry" |
| **Just want to try it quickly** | Internal Registry (Automated Script) | Section: "Quick Start with Internal Registry" |
| **CI/CD or expert users** | Internal Registry (One Command) | Section: "Quick Start with Internal Registry" |

## Two Setup Options

This project supports two different KinD deployment approaches:

1. **Standard Setup** - Uses external registries (Docker Hub, etc.) - Best for production
2. **Internal Registry Setup** - Self-contained with internal registry pod - Best for development

Choose the approach that best fits your development workflow and network environment.

### Install Required Packages

```bash
# Update system
sudo dnf update -y

# Install development tools and system components
sudo dnf install -y git make golang podman

# Switch to root for KinD installation and usage
sudo -s

# Install KinD as root
go install sigs.k8s.io/kind@latest

# Ensure KinD is in PATH for root
echo 'export PATH=$PATH:$(go env GOPATH)/bin' >> /root/.bashrc
source /root/.bashrc

# Verify installation
kind version
```

### Configure Podman for KinD

```bash
# Verify podman is working as root
podman --version

# Note: KinD has native Podman support since v0.11.0
# When running as root, the system-wide podman service is used
# If you encounter compatibility issues, you can optionally enable the system service:
# systemctl enable --now podman.socket
```

## Setting Up KinD Cluster

### Create KinD Configuration

The repository includes a pre-configured KinD configuration file (`kind-config.yaml`) for proper device plugin support. This configuration:

- Mounts host `/dev`, `/sys`, and `/proc` directories for device access
- Sets up proper device plugin directory mounting
- Configures both control-plane and worker nodes with required mounts

The configuration file is ready to use as-is.

### Important: Kernel Modules and Containers

**Critical Note**: Kernel modules must be loaded on the **host system**, not inside containers or KinD nodes. This is because:

- KinD nodes are containers that share the host kernel
- Kernel modules are kernel-level components that affect the entire system
- Containers don't have their own kernel modules
- Device files (like `/dev/vduse/*`) are created by the host kernel modules

The KinD configuration mounts the host's `/dev`, `/sys`, and `/proc` directories into the containers, giving them access to devices created by the host kernel.

### Create and Configure KinD Cluster

**Note**: Make sure you are running as root (`sudo -s`) before proceeding with these commands.

```bash
# Create KinD cluster (must run as root with Podman)
kind create cluster --config=kind-config.yaml

# Verify cluster is running
kubectl cluster-info
kubectl get nodes
```

## Deploying Containerized OpenVSwitch

Instead of installing OpenVSwitch on the host, deploy it as a privileged DaemonSet that runs in the host network namespace and provides OVS bridges to other pods.

**Important**: Deploy OpenVSwitch first as it provides the bridge infrastructure that the VDUSE device plugin depends on.

### Deploy the OVS DaemonSet

```bash
# Deploy OVS DaemonSet
make kind-deploy-ovs

# Verify deployment and check status
make kind-ovs-status

# Verify bridges are created and operational
kubectl exec -n kube-system -l app=openvswitch -c ovs-bridge-setup -- ovs-vsctl list-br
```

### Verify OVS Bridge Setup

```bash
# Check bridges and OVS status (comprehensive check)
make kind-ovs-status

# Test OVS functionality
kubectl exec -n kube-system -l app=openvswitch -c ovs-bridge-setup -- ovs-vsctl show
```

### OVS Access from Other Pods

Other pods can access the OVS bridges through the mounted directories. The OVS sockets and database are available at:

- **OVS database socket**: `/var/run/openvswitch/db.sock`
- **OVS control socket**: `/var/run/openvswitch/ovs-vswitchd.ctl`
- **OVS logs**: `/var/log/openvswitch/`

To access OVS from other pods, ensure they mount the OVS runtime directory:

```yaml
volumeMounts:
- name: ovs-run
  mountPath: /var/run/openvswitch
volumes:
- name: ovs-run
  hostPath:
    path: /var/run/openvswitch
```

## Building and Deploying the Device Plugin

**Note**: Continue running as root for all subsequent commands.

### Clone and Build the Project

```bash
# Clone the repository (as root)
git clone https://github.com/jm1/vduse-device-plugin.git
cd vduse-device-plugin

# Install dependencies
make deps

# Run tests to ensure everything works
make test

# Build the binary
make build-device-plugin

# Build container image
make container-build-device-plugin

# Load image into KinD cluster (requires root access)
kind load docker-image vduse-device-plugin:latest --name vduse-cluster
```

### Deploy the Device Plugin DaemonSet

```bash
# Deploy the device plugin
kubectl apply -f deployments/device-plugin.yaml

# Verify deployment
kubectl get pods -n kube-system -l app=vduse-device-plugin

# Check logs
kubectl logs -n kube-system -l app=vduse-device-plugin --tail=50

# Verify device plugin registration
kubectl describe nodes | grep vduse.com/device
```

## Building and Deploying the Webhook

### Build the Webhook Container Image

```bash
# Build the webhook (vduse-labeler) container image (as root)
podman build -f deployments/Dockerfile.labeler -t vduse-labeler:latest .

# Load webhook image into KinD cluster (requires root access)
kind load docker-image vduse-labeler:latest --name vduse-cluster
```

### Deploy the Webhook

```bash
# Create the vduse-system namespace
kubectl create namespace vduse-system

# Deploy the webhook
kubectl apply -f deployments/labeler.yaml

# Generate and configure TLS certificates (includes restart)
make generate-webhook-certs

# Verify webhook deployment
kubectl get pods -n vduse-system -l app=vduse-labeler

# Check webhook logs
kubectl logs -n vduse-system -l app=vduse-labeler --tail=50

# Verify webhook configuration
kubectl get mutatingadmissionwebhook vduse-labeler -o yaml
```

## Running the Device Plugin Example Pod

### Deploy the Example Pod

```bash
# Deploy the basic example pod
kubectl apply -f deployments/kind-example-pod.yaml

# Check pod status
kubectl get pods vduse-example

# View pod logs to see VDUSE device information
kubectl logs vduse-example

# Get detailed pod information
kubectl describe pod vduse-example
```

### Deploy the Multi-Device Example

```bash
# Extract and deploy the multi-device example
kubectl apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: vduse-multi-device-example
  namespace: default
  labels:
    app: vduse-multi-device-example
spec:
  containers:
  - name: vduse-consumer
    image: fedora:rawhide
    resources:
      limits:
        vduse.com/device: 2
      requests:
        vduse.com/device: 2
    securityContext:
      privileged: true
      capabilities:
        add:
        - SYS_ADMIN
    command:
    - /bin/bash
    - -c
    - |
      echo "=== Multi-Device VDUSE Example ==="
      echo "Requesting 2 VDUSE devices"
      echo ""
      echo "=== Environment Variables ==="
      env | grep VDUSE | sort || echo "No VDUSE environment variables found"
      echo ""
      echo "=== Available Devices ==="
      ls -la /dev/ | grep -E "(vduse|vdpa)" || echo "No VDUSE/vDPA devices found"
      echo ""
      while true; do
        echo "\$(date): Multi-device example running with \$(ls /dev/vduse/* /dev/vdpa* 2>/dev/null | wc -l) devices"
        sleep 60
      done
  restartPolicy: Never
  nodeSelector:
    kubernetes.io/os: linux
EOF

# Check multi-device pod
kubectl get pods vduse-multi-device-example
kubectl logs vduse-multi-device-example
```

## Verification and Testing

### Verify Complete Setup

```bash
# Check all components using Makefile targets
make kind-ovs-status              # OVS status and bridges
make kind-registry-status         # Registry status (for internal registry setup)

# Check pod status across all namespaces
kubectl get pods --all-namespaces | grep -E "(openvswitch|vduse|registry)"

# Verify node resources show VDUSE devices
kubectl describe nodes | grep -A 3 -B 3 vduse.com/device
```

### Test Device Allocation

```bash
# Create a test pod that requests VDUSE devices
kubectl apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: vduse-test
spec:
  containers:
  - name: test
    image: fedora:rawhide
    resources:
      limits:
        vduse.com/device: 1
      requests:
        vduse.com/device: 1
    securityContext:
      privileged: true
    command: ['sleep', '3600']
  restartPolicy: Never
EOF

# Wait for pod to start
kubectl wait --for=condition=Ready pod/vduse-test --timeout=60s

# Check environment variables and devices
kubectl exec vduse-test -- env | grep VDUSE
kubectl exec vduse-test -- ls -la /dev/ | grep vduse

# Clean up test pod
kubectl delete pod vduse-test
```

## Troubleshooting KinD Setup

### Common Issues and Solutions

**Note**: All troubleshooting commands should be run as root (`sudo -s`).

1. **KinD fails to detect Podman**:
   ```bash
   # Verify Podman is installed and working (as root)
   podman --version
   podman run hello-world
   ```

2. **KinD cluster creation fails**:
   ```bash
   # Check podman is working (as root)
   podman run hello-world
   
   # Verify KinD can use podman (as root)
   kind version
   
   # Check if running as root
   whoami  # Should output 'root'
   ```

3. **Device plugin pods in CrashLoopBackOff**:
   ```bash
   # Check device availability in nodes
   kubectl exec -it $(kubectl get pods -n kube-system -l app=vduse-device-plugin -o name | head -1) -- ls -la /dev/
   
   # Check kubelet logs
   podman exec vduse-cluster-control-plane journalctl -u kubelet --tail=50
   ```

4. **Webhook certificate issues**:
   ```bash
   # Regenerate certificates
   bash scripts/generate-webhook-certs.sh
   
   # Check webhook configuration
   kubectl get mutatingadmissionwebhook vduse-labeler -o yaml | grep caBundle
   ```

5. **VDUSE modules not available**:
   ```bash
   # Note: VDUSE may not be available in KinD containers
   # This is expected - the device plugin will still deploy for testing purposes
   kubectl logs -n kube-system -l app=vduse-device-plugin
   ```

6. **OpenVSwitch DaemonSet issues**:
   ```bash
   # Use Makefile target for comprehensive status check
   make kind-ovs-status
   
   # Check individual container logs if needed
   kubectl logs -n kube-system -l app=openvswitch -c ovsdb-server
   kubectl logs -n kube-system -l app=openvswitch -c ovs-vswitchd
   kubectl logs -n kube-system -l app=openvswitch -c ovs-bridge-setup
   
   # Restart OVS DaemonSet if needed
   kubectl rollout restart daemonset/openvswitch -n kube-system
   ```

7. **OVS bridges not created**:
   ```bash
   # Check comprehensive OVS status first
   make kind-ovs-status
   
   # Check bridge setup container logs for errors
   kubectl logs -n kube-system -l app=openvswitch -c ovs-bridge-setup --tail=50
   
   # Manually verify bridge creation
   kubectl exec -n kube-system -l app=openvswitch -c ovs-bridge-setup -- ovs-vsctl show
   ```

## Cleanup

### Remove KinD Cluster

**Note**: Cleanup commands should also be run as root.

```bash
# For standard setup - remove all components and cluster
make kind-cleanup

# For internal registry setup - comprehensive cleanup
make kind-cleanup-internal

# Manual cluster deletion (if Makefile targets fail)
kind delete cluster --name vduse-cluster
```

### Reset Environment

```bash
# Clean up podman containers and images (as root)
podman system prune -a --force

# Exit root shell when done
exit
```

This completes the setup for running the VDUSE device plugin in a KinD cluster on Fedora with Podman. The setup includes deploying containerized OpenVSwitch, building all components, deploying the device plugin daemon set, configuring the webhook, and running example pods to demonstrate functionality. 

### Containerized OpenVSwitch Architecture

The containerized approach provides several advantages over host-level OVS installation:

**Key Benefits:**
- **No Host Dependencies**: Eliminates the need to install OpenVSwitch packages on the host system
- **Kubernetes Native**: OVS lifecycle is managed by Kubernetes, enabling proper scaling and monitoring
- **Isolation**: OVS processes run in containers with controlled resource allocation
- **Portability**: The entire networking stack is portable across different Kubernetes clusters
- **Version Control**: OVS version is pinned to the container image, ensuring consistency

**Architecture Details:**
- **Host Network**: The OVS DaemonSet runs in `hostNetwork: true` mode to access host networking interfaces
- **Privileged Containers**: Required for loading kernel modules and creating network devices
- **Shared Runtime**: The `/var/run/openvswitch` directory is shared between OVS containers and consuming pods
- **DPDK Support**: Configured with userspace datapath for high-performance packet processing
- **Bridge Persistence**: Bridges are automatically recreated if they're accidentally deleted

**Access Pattern:**
Other pods access OVS bridges by mounting the shared runtime directory:
```yaml
volumeMounts:
- name: ovs-run
  mountPath: /var/run/openvswitch
volumes:
- name: ovs-run
  hostPath:
    path: /var/run/openvswitch
```

This architecture maintains full compatibility with existing VDUSE device plugin functionality while providing a cleaner, more maintainable deployment model.

**Quick Reference - Makefile Targets:**
```bash
# Dependency management
make deps                    # Install dependencies and vendor them
make vendor                  # Update vendor directory
make vendor-check            # Check if vendor directory is up to date

# OpenVSwitch DaemonSet management
make kind-deploy-ovs              # Deploy OVS DaemonSet  
make kind-undeploy-ovs            # Remove OVS DaemonSet
make kind-ovs-status              # Check OVS status and bridges
make kind-ovs-logs                # Show OVS container logs
make kind-ovs-restart             # Restart OVS DaemonSet

# Complete deployment with OVS
make kind-deploy-complete-with-ovs    # Deploy OVS + device plugin + webhook
make kind-undeploy-complete-with-ovs  # Remove all components

# OVS examples
make kind-deploy-ovs-example      # Deploy OVS example pod
make kind-undeploy-ovs-example    # Remove OVS example pod

# KinD cluster management
make kind-setup              # Create standard KinD cluster
make kind-cleanup            # Delete KinD cluster
make help                    # Show all available targets
```

## KinD Setup with Internal Registry

As an alternative to the standard setup above, you can use a completely self-contained approach with an internal container registry. This eliminates external dependencies and provides a faster development workflow.

### Internal Registry Overview

The internal registry approach:
- **Self-contained**: Everything runs within the KinD cluster
- **No external dependencies**: No need for Docker Hub or other external registries  
- **Simplified CI/CD**: Perfect for automated testing and development
- **Kubernetes-native**: All components managed through kubectl
- **Fast iteration**: Quick build/push/deploy cycles

### Quick Start with Internal Registry

#### Option 1: Automated Demo Script (Recommended for Learning)

The easiest way to get started is using the automated demo script:

```bash
# Switch to root (required for KinD with Podman)
sudo -s

# Clone the repository (if not already done)
git clone https://github.com/jm1/vduse-device-plugin.git
cd vduse-device-plugin

# Run the complete automated demo
./scripts/internal-registry-demo.sh

# View help and options
./scripts/internal-registry-demo.sh --help

# Clean up only (useful for development iterations)
./scripts/internal-registry-demo.sh --cleanup-only
```

#### Option 2: Complete Setup (One Command for CI/CD)

```bash
# Switch to root and run complete automated setup
sudo -s
make kind-complete-internal-setup
```

### Internal Registry Configuration

The internal registry setup uses these special configuration files:

- **`kind-config-internal.yaml`**: KinD cluster configured for internal registry
- **`deployments/kind-internal-registry.yaml`**: Registry pod deployment
- **`deployments/kind-device-plugin-internal.yaml`**: Device plugin using internal registry
- **`deployments/kind-labeler-internal.yaml`**: Webhook using internal registry

### Registry Access Points

#### From within the cluster:
```
internal-registry.registry-system.svc.cluster.local:5000
```

#### From the host machine:
```
localhost:30500  # via NodePort service
```

### Development Workflow with Internal Registry

#### Initial Setup
```bash
sudo -s
make kind-complete-internal-setup
```

#### Iterative Development
```bash
# Quick rebuild and deploy cycle:
make kind-dev-cycle-internal

# Complete rebuild (for major changes):
make kind-rebuild-and-deploy-internal
```

#### Manual Image Operations
```bash
# Build images locally
make container-build

# Tag for internal registry
podman tag vduse-device-plugin:latest localhost:30500/vduse-device-plugin:latest
podman tag vduse-labeler:latest localhost:30500/vduse-labeler:latest

# Push to internal registry
podman push localhost:30500/vduse-device-plugin:latest
podman push localhost:30500/vduse-labeler:latest

# Force pod restart to pull new images
kubectl rollout restart daemonset/vduse-device-plugin -n kube-system
kubectl rollout restart deployment/vduse-labeler -n vduse-system
```

### Testing with Internal Registry

#### Check Registry Status
```bash
# Registry pod status
kubectl get pods -n registry-system

# Registry contents and API access
make kind-registry-status
curl http://localhost:30500/v2/_catalog

# Registry logs
make kind-registry-logs
```

#### Run Example Pod
```bash
# Deploy test pod that requests VDUSE devices
kubectl apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: vduse-internal-test
spec:
  containers:
  - name: test
    image: fedora:rawhide
    resources:
      limits:
        vduse.com/device: 1
      requests:
        vduse.com/device: 1
    securityContext:
      privileged: true
    command: ['sleep', '3600']
  restartPolicy: Never
EOF

# Check pod status and environment
kubectl get pod vduse-internal-test
kubectl exec vduse-internal-test -- env | grep VDUSE
kubectl delete pod vduse-internal-test
```

### Useful Makefile Targets for Internal Registry

All targets should be run with `make <target>`:

| Target | Description |
|--------|-------------|
| `kind-complete-internal-setup` | Full automated setup |
| `kind-setup-internal` | Create cluster with internal registry support |
| `kind-setup-internal-registry` | Deploy registry pod |
| `kind-push-to-internal-registry` | Push images to internal registry |
| `kind-deploy-with-internal-registry` | Deploy components using internal registry |
| `kind-dev-cycle-internal` | Quick build/push/restart cycle |
| `kind-registry-status` | Show registry status and contents |
| `kind-cleanup-internal` | Delete cluster |
| `kind-undeploy-internal` | Remove all internal registry components |

### Internal Registry vs Standard Setup

| Aspect | Internal Registry | Standard Setup |
|--------|------------------|----------------|
| **External Dependencies** | ✅ None | ⚠️ Requires external registry |
| **Development Speed** | ✅ Very fast iteration | ⚠️ Network dependent |
| **Resource Usage** | ❌ Uses cluster resources | ✅ External resources |
| **Persistence** | ❌ Lost on cluster deletion | ✅ Images persist |
| **Network Requirements** | ✅ Works offline | ❌ Requires internet |
| **Setup Complexity** | ✅ Simple automation | ⚠️ Manual registry config |

### Advanced Internal Registry Features

For advanced configuration options including TLS, authentication, persistent storage, and performance tuning, see the comprehensive guide:

📖 **[INTERNAL_REGISTRY_SETUP.md](INTERNAL_REGISTRY_SETUP.md)**

### When to Use Internal Registry

**Use Internal Registry for:**
- Development and testing
- CI/CD pipelines
- Offline development
- Fast iteration cycles
- Self-contained demos

**Use Standard Registry for:**
- Production deployments
- Multi-cluster setups
- Long-term image storage
- Team collaboration with shared images

### Cleanup Internal Registry

```bash
# Remove internal registry components only (keep cluster)
make kind-undeploy-internal

# Remove entire cluster and all components
make kind-cleanup-internal
``` 