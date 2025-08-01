# VDUSE Device Plugin - Internal Registry Setup

This guide explains how to set up and use an internal container registry within a kind cluster for developing and testing the VDUSE device plugin. This approach keeps everything self-contained and eliminates the need for external registries.

## Overview

The internal registry approach runs a Docker registry as a pod inside your kind cluster. This provides:

- **Self-contained environment**: Everything runs within the cluster
- **No external dependencies**: No need for Docker Hub or other external registries
- **Simplified CI/CD**: Perfect for automated testing and development
- **Kubernetes-native**: All components managed through kubectl
- **Faster deployments**: Pre-built OpenVSwitch images eliminate runtime package installation

## Architecture

```
┌──────────────────────────────────────────────────────────────────────────────┐
│                              Kind Cluster                                   │
│                                                                              │
│  ┌──────────────┐  ┌───────────────────────────────────┐  ┌──────────────┐  │
│  │registry-system│  │           kube-system             │  │ vduse-system │  │
│  │               │  │                                   │  │              │  │
│  │ ┌───────────┐ │  │ ┌─────────────┐  ┌─────────────┐ │  │ ┌──────────┐ │  │
│  │ │ Registry  │ │  │ │Device Plugin│  │     OVS     │ │  │ │ Webhook  │ │  │
│  │ │   Pod     │ │  │ │ DaemonSet   │  │ DaemonSet   │ │  │ │Deployment│ │  │
│  │ └───────────┘ │  │ └─────────────┘  └─────────────┘ │  │ └──────────┘ │  │
│  └──────────────┘  └───────────────────────────────────┘  └──────────────┘  │
│         │                      │                │                  │        │
│         └──────────────────────┼────────────────┼──────────────────┘        │
│                                │                │                           │
└────────────────────────────────┼────────────────┼───────────────────────────┘
                                 │                │
                    ┌─────────────▼────────────────▼─────────────┐
                    │         Host Development                   │
                    │                                            │
                    │  podman build/push (3 images)             │
                    │  via localhost:30500                      │
                    └────────────────────────────────────────────┘
```

## Prerequisites

- Linux system (tested on Fedora 42+)
- kind v0.11.0+
- kubectl
- podman
- make
- Go 1.24+ (for building from source)

**Important**: Before proceeding with the internal registry setup, ensure you have completed the **system configuration steps** described in the main [KinD Setup Guide](README.md#important-system-configuration-before-starting-kind), including:
- Hugepages allocation (512MB required for OVS with DPDK)
- inotify resource limits configuration
- SELinux configuration for OpenVSwitch operations

These system-level configurations are required for both standard and internal registry setups.

## Quick Start

### Option 1: Automated Demo Script

The easiest way to get started is using the automated demo script:

```bash
# Run the complete demo
./scripts/internal-registry-demo.sh

# Show help
./scripts/internal-registry-demo.sh --help

# Clean up only
./scripts/internal-registry-demo.sh --cleanup-only
```

### Option 2: Manual Step-by-Step

1. **Create kind cluster with internal registry support:**
   ```bash
   make kind-setup-internal
   ```

2. **Deploy internal registry:**
   ```bash
   make kind-setup-internal-registry
   ```

3. **Build and push images:**
   ```bash
   make kind-push-to-internal-registry
   ```

4. **Deploy components:**
   ```bash
   make kind-deploy-with-internal-registry
   ```

5. **Verify deployment:**
   ```bash
   make kind-registry-status
   kubectl get pods --all-namespaces
   ```

### Option 3: Complete Setup (One Command)

```bash
make kind-complete-internal-setup
```

## Configuration Files

### Kind Cluster Configuration

The `kind-config-internal.yaml` file configures:

- **Registry mirrors**: Containerd configured to use internal registry
- **Insecure registry**: Allows HTTP access to internal registry
- **Device access**: Mounts host `/dev`, `/sys`, `/proc` for device plugin
- **Port mapping**: Exposes registry on host port 5000 via NodePort

### Registry Configuration

The `deployments/kind-internal-registry.yaml` includes:

- **Registry deployment**: Single replica registry pod
- **Persistent storage**: 10Gi emptyDir volume (non-persistent)
- **Service configuration**: ClusterIP for internal access
- **NodePort service**: External access via port 30500
- **Resource limits**: 500m CPU, 512Mi memory

### Deployment Manifests

- `deployments/kind-device-plugin-internal.yaml`: Device plugin using internal registry
- `deployments/kind-labeler-internal.yaml`: Webhook using internal registry
- `deployments/kind-ovs-daemonset-internal.yaml`: OpenVSwitch DaemonSet using internal registry

All components use the registry URL: `internal-registry.registry-system.svc.cluster.local:5000`

### Container Images

Three images are built and managed through the internal registry:

1. **`vduse-device-plugin`**: The VDUSE device plugin binary and dependencies
2. **`vduse-labeler`**: The admission controller webhook for pod labeling
3. **`vduse-ovs`**: Pre-built OpenVSwitch container with all packages installed

## Makefile Targets

### Setup Targets

| Target | Description |
|--------|-------------|
| `setup-kind-internal` | Create kind cluster with internal registry support |
| `setup-internal-registry` | Deploy registry pod inside cluster |
| `complete-internal-setup` | Full automated setup |

### Build and Deploy Targets

| Target | Description |
|--------|-------------|
| `build-for-internal-registry` | Tag images for internal registry |
| `push-to-internal-registry` | Push images to internal registry (all 3 images) |
| `deploy-with-internal-registry` | Deploy all components using internal registry |
| `deploy-ovs-internal` | Deploy only OpenVSwitch using internal registry |

### Development Targets

| Target | Description |
|--------|-------------|
| `dev-cycle-internal` | Quick build/push/restart cycle |
| `rebuild-and-deploy-internal` | Full rebuild and redeploy |

### Management Targets

| Target | Description |
|--------|-------------|
| `registry-status` | Show registry status and contents |
| `registry-logs` | Show registry logs |
| `cleanup-internal-registry` | Remove registry components |
| `undeploy-internal` | Remove all internal registry components |
| `undeploy-ovs-internal` | Remove only OpenVSwitch (internal registry) |
| `cleanup-kind-internal` | Delete kind cluster |

## Registry Access

### Internal Cluster Access

From within the cluster, the registry is available at:
```
internal-registry.registry-system.svc.cluster.local:5000
```

### External Host Access

From the host machine, the registry is available at:
```
localhost:30500  # via NodePort service
```

### Registry API Examples

```bash
# List repositories
curl http://localhost:30500/v2/_catalog

# List tags for a repository
curl http://localhost:30500/v2/vduse-device-plugin/tags/list

# Get manifest for specific image
curl http://localhost:30500/v2/vduse-device-plugin/manifests/latest
```

## Development Workflow

### Initial Setup

```bash
# Create cluster and deploy registry
make kind-complete-internal-setup
```

### Iterative Development

```bash
# Make code changes, then:
make kind-dev-cycle-internal

# Or for full rebuild:
make kind-rebuild-and-deploy-internal
```

### Manual Image Operations

```bash
# Build images locally
make container-build

# Tag for internal registry
podman tag vduse-device-plugin:latest localhost:30500/vduse-device-plugin:latest
podman tag vduse-labeler:latest localhost:30500/vduse-labeler:latest

# Push to internal registry
podman push localhost:30500/vduse-device-plugin:latest
podman push localhost:30500/vduse-labeler:latest
podman push localhost:30500/vduse-ovs:latest

# Force pod restart to pull new images
kubectl rollout restart daemonset/vduse-device-plugin -n kube-system
kubectl rollout restart deployment/vduse-labeler -n vduse-system
kubectl rollout restart daemonset/openvswitch -n kube-system
```

## Testing and Verification

### Check Registry Status

```bash
# Registry pod status
kubectl get pods -n registry-system

# Registry contents
make kind-registry-status

# Registry logs
make kind-registry-logs
```

### Verify Device Plugin

```bash
# Check device plugin pods
kubectl get pods -n kube-system -l app=vduse-device-plugin

# Check device plugin logs
kubectl logs -n kube-system -l app=vduse-device-plugin

# Check OpenVSwitch pods
kubectl get pods -n kube-system -l app=openvswitch

# Check OVS logs
kubectl logs -n kube-system -l app=openvswitch -c ovsdb-server
kubectl logs -n kube-system -l app=openvswitch -c ovs-vswitchd
kubectl logs -n kube-system -l app=openvswitch -c ovs-bridge-setup

# Check node resources
kubectl describe nodes | grep vduse.com/device
```

### Test with Example Pod

```bash
# Deploy test pod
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

# Check pod status
kubectl get pod vduse-test
kubectl describe pod vduse-test

# Check environment variables
kubectl exec vduse-test -- env | grep VDUSE

# Clean up
kubectl delete pod vduse-test
```

## Troubleshooting

### Common Issues

#### Registry Pod Not Starting

```bash
# Check pod status
kubectl describe pod -n registry-system -l app=internal-registry

# Check events
kubectl get events -n registry-system --sort-by='.lastTimestamp'

# Check registry logs
kubectl logs -n registry-system -l app=internal-registry
```

#### Images Not Pulling

```bash
# Check if registry is accessible from nodes
kubectl run debug --image=busybox --rm -it --restart=Never -- \
  wget -qO- http://internal-registry.registry-system.svc.cluster.local:5000/v2/_catalog

# Check containerd configuration on nodes
kubectl exec -n kube-system -it <device-plugin-pod> -- \
  crictl info | grep -A 10 registry

# Restart containerd if needed
kubectl get nodes -o name | xargs -I {} kubectl debug {} -it --image=busybox -- \
  chroot /host systemctl restart containerd
```

#### Port Forwarding Issues

```bash
# Check if port forwarding process exists
ps aux | grep "kubectl port-forward"

# Kill existing port forwarding
pkill -f "kubectl port-forward.*registry"

# Manual port forward
kubectl port-forward -n registry-system svc/internal-registry 5000:5000 &
```

#### Image Push Failures

```bash
# Check if registry is accessible from host
curl http://localhost:30500/v2/

# Check podman daemon
podman info

# Try with insecure registry flag
podman push --tls-verify=false localhost:30500/vduse-device-plugin:latest
```

### Debugging Commands

```bash
# Complete cluster status
kubectl get all --all-namespaces

# Check resource usage
kubectl top nodes
kubectl top pods --all-namespaces

# Check registry storage
kubectl exec -n registry-system -it <registry-pod> -- du -sh /var/lib/registry

# Check network connectivity
kubectl run netshoot --image=nicolaka/netshoot --rm -it --restart=Never
```

## Performance Considerations

### Resource Usage

The internal registry pod uses:
- **CPU**: 100m requests, 500m limits
- **Memory**: 128Mi requests, 512Mi limits
- **Storage**: 10Gi emptyDir (non-persistent)

### Image Sizes

Approximate compressed image sizes:
- **vduse-device-plugin**: ~50MB (Go binary + minimal Alpine)
- **vduse-labeler**: ~50MB (Go binary + minimal Alpine)
- **vduse-ovs**: ~400MB (Fedora + OpenVSwitch packages)

### Optimization Tips

1. **Increase registry resources** for large images:
   ```yaml
   resources:
     limits:
       cpu: 1000m
       memory: 1Gi
   ```

2. **Use persistent storage** for registry data:
   ```yaml
   volumes:
   - name: registry-storage
     hostPath:
       path: /tmp/registry-data
   ```

3. **Enable garbage collection**:
   ```bash
   kubectl exec -n registry-system <registry-pod> -- \
     registry garbage-collect /etc/docker/registry/config.yml
   ```

## Limitations

### Data Persistence

- **EmptyDir storage**: Registry data is lost when pod restarts
- **No backup**: Images must be rebuilt after cluster recreation
- **Single replica**: No high availability

### Performance

- **Resource sharing**: Competes with other cluster workloads
- **I/O limitations**: Limited by cluster storage performance
- **Network overhead**: Additional hop for image pulls

### Security

- **Insecure registry**: No TLS encryption by default
- **No authentication**: Registry is open to all cluster pods
- **No authorization**: No push/pull restrictions

## Advanced Configuration

### Enable TLS

1. Generate certificates:
   ```bash
   openssl req -newkey rsa:4096 -nodes -sha256 -keyout registry.key \
     -x509 -days 365 -out registry.crt \
     -subj "/CN=internal-registry.registry-system.svc.cluster.local"
   ```

2. Create secret:
   ```bash
   kubectl create secret tls registry-tls \
     --cert=registry.crt --key=registry.key -n registry-system
   ```

3. Update deployment to use TLS.

### Add Authentication

1. Create htpasswd file:
   ```bash
   podman run --rm --entrypoint htpasswd httpd:2 -Bbn user password > htpasswd
   ```

2. Create secret:
   ```bash
   kubectl create secret generic registry-auth \
     --from-file=htpasswd -n registry-system
   ```

3. Update deployment configuration.

### Persistent Storage

Use a persistent volume for registry data:

```yaml
volumes:
- name: registry-storage
  persistentVolumeClaim:
    claimName: registry-pvc
```

## Comparison with External Registry

| Aspect | Internal Registry | External Registry |
|--------|------------------|-------------------|
| **Setup Complexity** | ✅ Simple kubectl apply | ⚠️ Network configuration |
| **Persistence** | ❌ Lost on cluster deletion | ✅ Survives cluster recreation |
| **Performance** | ❌ Competes with workloads | ✅ Dedicated resources |
| **Resource Usage** | ❌ Uses cluster resources | ✅ Outside cluster limits |
| **Multi-cluster** | ❌ One per cluster | ✅ Can serve multiple clusters |
| **Development Speed** | ✅ Fast iteration | ⚠️ Network dependency |

## Best Practices

1. **Use for development only**: Not recommended for production
2. **Monitor resource usage**: Registry can consume significant resources
3. **Clean up regularly**: Remove old/unused images
4. **Backup important images**: Push to external registry for persistence
5. **Use meaningful tags**: Avoid overwriting `latest` frequently

## Next Steps

After setting up the internal registry:

1. **Explore the demo**: Run `./scripts/internal-registry-demo.sh`
2. **Customize configuration**: Modify registry settings as needed
3. **Integrate with CI/CD**: Use in automated testing pipelines
4. **Monitor usage**: Set up resource monitoring
5. **Plan migration**: Consider external registry for production use

## Support

For issues with the internal registry setup:

1. Check the troubleshooting section above
2. Review registry logs: `make kind-registry-logs`
3. Check cluster events: `kubectl get events --all-namespaces`
4. Open an issue in the project repository 