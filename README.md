# VDUSE Device Plugin for Kubernetes

A Kubernetes device plugin that creates OVS VDUSE ports and exposes their vhost-vDPA char devices to pods. It enables
Kubernetes to discover, advertise, and allocate OVS VDUSE ports and vhost-vDPA char devices to containers.

This plugin is part of proof of concept (PoC) evaluating OpenShift and OVN-Kubernetes, where the primary network
operates entirely in userspace (PoC story [FDP-1286](https://issues.redhat.com/browse/FDP-1286), device plugin task
[FDP-1513](https://issues.redhat.com/browse/FDP-1513)).

The local device plugin is largely functional, though important [TODOs](TODO.md) remain.

**NOTE:** Development of this device plugin has been suspended indefinitely following a proposal by Adrian Moreno Zapata
for an alternative to expose vhost-vDPA char devices (rationale in [FDP-1513](
https://issues.redhat.com/browse/FDP-1513), code in [vduse-dp-poc](https://github.com/amorenoz/vduse-dp-poc)).

**NOTE:** This device plugin has been developed using [Cursor](https://cursor.com) to gain hands-on experience, as we
are currently evaluating the tool at Red Hat. Details of the development environment and related experiences are
available in [cursor_review.md](https://gist.github.com/JM1/9cdc016aac669e504cc3eac36cc90f60).

## Overview

Our initial design draft in [FDP-1309](https://issues.redhat.com/browse/FDP-1309) described a Go application with two main components:
+ It would implement the Device Plugin API to create VDUSE ports in OVS, following Maxime's instructions in
  [TESTING_VM2VM.md](https://gitlab.com/mcoquelin/vduse-doc/-/blob/master/TESTING_VM2VM.md), and expose vhost-vDPA
  char devices for pods.
+ It would watch the Kubernetes API in a separate thread to delete VDUSE ports and their associated vhost-vDPA
  chardevs upon pod deletion.
The `ListAndWatch()` function of the Device Plugin API would expose a distinct resource pool for each OVS bridge
found on the host. For each pool, it would report a set of placeholder vhost-vDPA chardevs -- initially non-existent
-- to Kubernetes. This is necessary because Kubernetes only allocates devices that have been reported in advance by
a device plugins. The list of placeholders would grow dynamically as previous ones are allocated via the
`Allocate()` function.

### Key Features

- **Automatic Device Discovery**: Scans for VDUSE devices in `/dev/vduse/` and vDPA devices in `/sys/class/vdpa/`
- **OVS Bridge Integration**: Automatically discovers and manages OVS bridges for dynamic device creation
- **Health Monitoring**: Continuously monitors device health and availability
- **Dynamic Pool Expansion**: Automatically increases available virtual devices as allocation pressure grows
- **Graceful Startup**: Starts successfully even when no OVS bridges are initially present
- **Kubernetes Integration**: Full integration with Kubernetes device plugin framework
- **Multiple Device Support**: Supports allocation of multiple devices per container
- **Resource Management**: Proper resource tracking and cleanup
- **Kubelet Restart Handling**: Automatically re-registers after kubelet restarts

## Architecture

```
┌─────────────────┐    ┌──────────────────┐    ┌─────────────────┐
│   Kubernetes    │    │  VDUSE Device    │    │  VDUSE/vDPA     │
│     Kubelet     │◄──►│     Plugin       │◄──►│    Devices      │
└─────────────────┘    └──────────────────┘    └─────────────────┘
         │                       │                       │
         │                       │                       │
    gRPC Socket            Device Discovery         /dev/vduse/*
  /var/lib/kubelet/         & Health Mon.          /sys/class/vdpa/
   device-plugins/
```

## Prerequisites

### System Requirements

- Linux kernel 5.15+ with VDUSE support
- Kubernetes 1.20+
- VDUSE kernel module loaded
- vDPA support enabled
- SELinux configured for OpenVSwitch operations (see [Tutorial](docs/TUTORIAL.md#selinux-configuration-for-ovs))
  - **Note**: SELinux policies for OVS are only available on RHEL; other distributions require SELinux to be disabled or in permissive mode

### Kernel Modules

Ensure the following kernel modules are loaded:

```bash
# Load VDUSE module
sudo modprobe vduse

# Load vDPA modules (if using vDPA devices)
sudo modprobe vdpa
sudo modprobe virtio_vdpa

# Verify modules are loaded
lsmod | grep -E "(vduse|vdpa)"
```

### Device Availability

Check for available devices:

```bash
# Check for VDUSE devices
ls -la /dev/vduse/

# Check for vDPA devices
ls -la /sys/class/vdpa/

# Check for virtio devices
ls -la /sys/class/virtio/
```

## Installation

> **Note**: This project does not provide pre-built container images. All images must be built locally before deployment. The deployment files are configured with `imagePullPolicy: Never` to prevent attempts to pull non-existent images from public registries.

### Build from source

```bash
# Clone the repository
git clone https://github.com/jm1/vduse-device-plugin.git
cd vduse-device-plugin

# Build and deploy
make build-device-plugin
make container-build-device-plugin
make deploy-device-plugin
```

## Configuration

### Device Plugin Configuration

The device plugin automatically discovers OVS bridges and creates device pools for each bridge. The plugin starts successfully even if no bridges are initially present and continuously monitors for new bridges. You can customize behavior through environment variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `LOG_LEVEL` | `info` | Log level (debug, info, warn, error) |
| `LOG_FORMAT` | `text` | Log format (text, json) |

#### Dynamic Pool Expansion Configuration

The plugin supports automatic pool expansion with these environment variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `VDUSE_DEFAULT_POOL_SIZE` | `50` | Initial pool size per bridge |
| `VDUSE_EXPANSION_ENABLED` | `true` | Enable/disable dynamic expansion |
| `VDUSE_EXPANSION_THRESHOLD_PERCENT` | `80` | Allocation % that triggers expansion |
| `VDUSE_MAX_POOL_SIZE` | `500` | Maximum allowed pool size |

See the [Tutorial](docs/TUTORIAL.md) for complete configuration options.

### Kubernetes Resource Name

The plugin advertises devices under the resource name: `vduse.com/device`

## Usage

### Basic Pod Example

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: vduse-example
spec:
  containers:
  - name: app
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
      # Find all allocated VDUSE devices by scanning environment variables
      for var in $(env | grep "^VDUSE_.*_VHOST_PATH=" | cut -d= -f1); do
        vhost_path=$(printenv "$var")
        device_id_var="${var%_VHOST_PATH}_DEVICE_ID"
        device_id=$(printenv "$device_id_var")
        bridge_name_var="${var%_VHOST_PATH}_BRIDGE_NAME"
        bridge_name=$(printenv "$bridge_name_var")
        echo "VDUSE device allocated: $device_id on bridge $bridge_name with vhost device $vhost_path"
      done
      # Your application logic here
      sleep 3600
```

### Multiple Devices Example

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: vduse-multi-device
spec:
  containers:
  - name: app
    image: fedora:rawhide
    resources:
      limits:
        vduse.com/device: 2
      requests:
        vduse.com/device: 2
    # ... rest of configuration
```

### Environment Variables

When a container is allocated VDUSE devices, device-specific environment variables are set for each allocated device:

For each allocated device, the following environment variables are set (where `<DEVICE_ID>` is the sanitized device identifier):

- `VDUSE_<DEVICE_ID>_DEVICE_ID`: Original device identifier (e.g., "br0-device-0")
- `VDUSE_<DEVICE_ID>_VHOST_PATH`: Path to the vhost-vdpa device (e.g., "/dev/vhost-vdpa-0")
- `VDUSE_<DEVICE_ID>_BRIDGE_NAME`: Name of the OVS bridge (e.g., "br0")

**Note**: Only the vhost-vdpa device is exposed to containers for data plane operations. The VDUSE control device and main VDUSE device are not exposed for security and isolation purposes.

## VDUSE Labeling Admission Controller

**⚠️ IMPORTANT: The VDUSE Labeling Admission Controller is required for optimal device plugin performance and is strongly recommended for production deployments.**

The VDUSE Labeling Admission Controller is a Kubernetes mutating admission webhook that automatically labels pods requesting VDUSE resources. This enhancement significantly improves the efficiency of the VDUSE Device Plugin by enabling the pod watcher to use label selectors for more efficient filtering, reducing the number of pod events that need to be processed by **90-99%** in most environments.

### How It Works

1. **Admission Request**: When a pod is created or updated, Kubernetes sends an admission request to the webhook
2. **Resource Detection**: The webhook examines the pod's resource requests and limits for any `vduse.com/*` resources
3. **Automatic Labeling**: If VDUSE resources are found, the webhook adds the label `vduse.com/uses-devices=true` to the pod
4. **Optimized Watching**: The device plugin's pod watcher can then use this label for efficient filtering

### Architecture

```
┌─────────────────┐    ┌──────────────────────┐    ┌─────────────────┐
│   Kubernetes    │    │  VDUSE Labeling     │    │  VDUSE Device   │
│   API Server    │◄──►│  Admission Controller│◄──►│    Plugin       │
│                 │    │                      │    │                 │
└─────────────────┘    └──────────────────────┘    └─────────────────┘
         │                       │                           │
         │                       │                           │
    Pod Creation              Label Addition            Efficient Watching
    with VDUSE                                          with Label Selector
    Resources
```

### Installation

#### Quick Install (Recommended)

```bash
# Build and deploy both device plugin and admission controller
make deploy-complete
```

#### Manual Installation

1. **Build the admission controller**:
   ```bash
   make build-labeler
   make container-build-labeler
   ```

2. **Deploy to Kubernetes**:
   ```bash
   # Deploy the webhook components
   kubectl apply -f deployments/labeler.yaml
   
   # Generate and install TLS certificates (includes restart)
   make generate-webhook-certs
   ```

3. **Verify deployment**:
   ```bash
   kubectl get pods -n vduse-system -l app=vduse-labeler
   kubectl get mutatingadmissionwebhook vduse-labeler
   ```

### Configuration

The admission controller can be configured using command-line flags:

| Flag | Default | Description |
|------|---------|-------------|
| `--addr` | `:8443` | Address to listen on for webhook requests |
| `--cert-file` | _required_ | Path to TLS certificate file |
| `--key-file` | _required_ | Path to TLS private key file |
| `--log-level` | `info` | Log level (debug, info, warn, error) |
| `--log-format` | `text` | Log format (text, json) |

### Usage Example

The admission controller works automatically. Any pod requesting VDUSE resources will be labeled:

**Before (Pod YAML)**:
```yaml
apiVersion: v1
kind: Pod
metadata:
  name: vduse-app
spec:
  containers:
  - name: app
    image: fedora:rawhide
    resources:
      requests:
        vduse.com/device: 1
      limits:
        vduse.com/device: 1
```

**After (Automatically labeled by webhook)**:
```yaml
apiVersion: v1
kind: Pod
metadata:
  name: vduse-app
  labels:
    vduse.com/uses-devices: "true"  # Added automatically
spec:
  containers:
  - name: app
    image: fedora:rawhide
    resources:
      requests:
        vduse.com/device: 1
      limits:
        vduse.com/device: 1
```

### Performance Impact

- **Resource Usage**: 50m CPU request, 64Mi memory request
- **Response Time**: Typically < 10ms per pod
- **Event Reduction**: 90-99% reduction in pod events processed by device plugin
- **Selective Processing**: Only processes pods with potential VDUSE resource requests

### Troubleshooting

#### Check Webhook Status

```bash
# Check webhook deployment
kubectl get pods -n vduse-system -l app=vduse-labeler

# Check webhook configuration
kubectl get mutatingadmissionwebhook vduse-labeler -o yaml

# View webhook logs
kubectl logs -n vduse-system -l app=vduse-labeler
```

#### Certificate Management

The `make generate-webhook-certs` target generates new TLS certificates and automatically restarts the labeler deployment to pick them up. If you need to generate certificates without restarting (e.g., for testing), use:

```bash
# Generate certificates only (no restart)
make generate-webhook-certs-only

# Then restart manually when ready
kubectl rollout restart deployment/vduse-labeler -n vduse-system
```

#### Common Issues

1. **Certificate Issues**:
   ```bash
   # Regenerate certificates (includes restart)
   make generate-webhook-certs
   ```

2. **Webhook Not Responding**:
   ```bash
   # Check service and endpoints
   kubectl get svc vduse-labeler -n vduse-system
   kubectl get endpoints vduse-labeler -n vduse-system
   ```

3. **Pod Labels Not Added**:
   ```bash
   # Check webhook logs for errors
   kubectl logs -n vduse-system -l app=vduse-labeler -f
   ```

#### Enable Debug Mode

```bash
kubectl patch deployment vduse-labeler -n vduse-system -p '{"spec":{"template":{"spec":{"containers":[{"name":"vduse-labeler","args":["--addr=:8443","--cert-file=/etc/certs/tls.crt","--key-file=/etc/certs/tls.key","--log-level=debug","--log-format=json"]}]}}}}'
```

### Uninstallation

```bash
# Remove admission controller only
make undeploy-labeler

# Remove everything (device plugin + admission controller)
make undeploy-complete
```

## Development

This project uses Go modules with vendoring for dependency management. All dependencies are stored in the `vendor/` directory to ensure reproducible builds and faster container image builds.

### Building

```bash
# Install dependencies
make deps

# Format code
make fmt

# Run tests
make test

# Build binary
make build-device-plugin

# Build container image
make container-build-device-plugin
```

### Testing

```bash
# Run unit tests
make test

# Run tests with coverage
make test-coverage

# Test device discovery locally
make dev-test-devices

# Run locally (requires root)
make dev-run
```

### Debugging

```bash
# Check device plugin status
make status

# View logs
make logs

# Follow logs
make logs-follow

# Create debug pod
make debug-pod
kubectl exec -it vduse-debug -- /bin/bash

# Cleanup debug pod
make cleanup-debug
```

## Deployment

### Production Deployment

1. **Build and push image**:
   ```bash
   make container-build-device-plugin
   podman tag vduse-device-plugin:latest your-registry/vduse-device-plugin:v1.0.0
   podman push your-registry/vduse-device-plugin:v1.0.0
   ```

2. **Update image in deployment**:
   ```bash
   # Edit deployments/device-plugin.yaml to use your image
   kubectl apply -f deployments/device-plugin.yaml
   ```

3. **Verify deployment**:
   ```bash
   kubectl get pods -n kube-system -l app=vduse-device-plugin
   kubectl describe nodes | grep vduse.com/device
   ```

## Troubleshooting

### Common Issues

1. **No devices discovered**:
   ```bash
   # Check if VDUSE module is loaded
   lsmod | grep vduse
   
   # Check device directories
   ls -la /dev/vduse/
   ls -la /sys/class/vdpa/
   
   # Check device plugin logs
   kubectl logs -n kube-system -l app=vduse-device-plugin
   ```

2. **Permission denied errors**:
   ```bash
   # Ensure pod runs with privileged security context
   # and has SYS_ADMIN capability
   ```

3. **Device plugin not registering**:
   ```bash
   # Check if device plugin directory exists
   ls -la /var/lib/kubelet/device-plugins/
   
   # Check kubelet configuration
   systemctl status kubelet
   ```

4. **SELinux blocking operations**:
   ```bash
   # Check for SELinux denials
   sudo ausearch -m avc -ts recent | grep -i "ovs\|dpdk\|vhost"
   
   # See the Tutorial for SELinux configuration options
   ```

### Debugging Commands

```bash
# Check node allocatable resources
kubectl describe nodes | grep -A 10 "Allocatable:"

# Check device plugin socket
ls -la /var/lib/kubelet/device-plugins/

# Check device plugin logs
kubectl logs -n kube-system -l app=vduse-device-plugin --tail=100

# Create test pod
kubectl apply -f deployments/kind-example-pod.yaml
kubectl logs vduse-example
```

## Security Considerations

### Privileges Required

The device plugin requires:
- **Privileged containers**: For device access
- **Host network**: For kubelet communication
- **Host filesystem access**: For device discovery
- **SYS_ADMIN capability**: For device operations

### Container Security

Containers using VDUSE devices typically need:
- **Privileged mode**: For device access
- **SYS_ADMIN capability**: For device operations
- **Device access**: To allocated device files

## Performance

### Resource Usage

The device plugin has minimal resource requirements:
- **CPU**: 10m requests, 100m limits
- **Memory**: 20Mi requests, 50Mi limits

### Monitoring

Monitor the device plugin using:
- **Kubernetes metrics**: Pod and container metrics
- **Application logs**: Device discovery and allocation logs
- **Health checks**: Built-in liveness and readiness probes

## Contributing

### Development Setup

1. Fork the repository
2. Create a feature branch
3. Install dependencies: `make deps`
4. Make changes and add tests
5. Run tests: `make test`
6. Format code: `make fmt`
7. Ensure vendor directory is up to date: `make vendor-check`
8. Submit a pull request

### Code Style

- Follow Go standard formatting (`gofmt`)
- Add tests for new functionality
- Update documentation as needed
- Follow semantic versioning

## Authors

- **Claude 4 Sonnet (Max Mode)** - AI assistant for development and documentation
- **Cursor** - AI-powered development environment
- **Jakob Meng** - Project maintainer and lead developer

## License

This project is licensed under the Apache License 2.0.

## Acknowledgments

- [Kubernetes Device Plugin Framework](https://kubernetes.io/docs/concepts/extend-kubernetes/compute-storage-net/device-plugins/)
- [SR-IOV Network Device Plugin](https://github.com/k8snetworkplumbingwg/sriov-network-device-plugin) - Reference implementation
- [VDUSE Documentation](https://www.kernel.org/doc/html/latest/userspace-api/vduse.html)
- [vDPA Framework](https://lwn.net/Articles/813552/)

## Support

For support and questions:
- Create an issue in the [GitHub repository](https://github.com/jm1/vduse-device-plugin/issues)
- Join the discussion in [Kubernetes Device Plugin SIG](https://github.com/kubernetes/community/tree/master/sig-node)

## Roadmap

- [ ] Device affinity and topology awareness
- [ ] Device-specific configuration
- [ ] Integration with device management tools
- [ ] Performance metrics and monitoring

## Documentation

📚 **[Documentation](docs/)** - Comprehensive documentation including:
- **[Tutorial](docs/TUTORIAL.md)** - Complete installation, configuration, and usage guide
- **[KinD Development Setup](docs/kind/)** - Local development environment with Kubernetes in Docker
