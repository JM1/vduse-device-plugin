# OVS Bridge-Based VDUSE Device Plugin

This document explains the OVS bridge-based functionality of the VDUSE Device Plugin for Kubernetes.

## Overview

The VDUSE device plugin has been enhanced to work with Open vSwitch (OVS) bridges. Instead of discovering existing VDUSE devices, the plugin now:

1. **Discovers OVS bridges** on the system
2. **Creates separate device pools** for each bridge 
3. **Dynamically creates VDUSE devices** when pods request them
4. **Attaches devices to the vDPA bus** automatically
5. **Cleans up devices** when pods are deleted

**Note**: The device plugin will start successfully even if no OVS bridges are found initially. It continuously monitors for new bridges and will automatically discover and manage them when they are added later.

## Architecture

```
┌─────────────────────┐    ┌──────────────────────┐    ┌─────────────────┐
│   Kubernetes        │    │  Multi-Plugin        │    │  OVS Bridges    │
│     Kubelet         │◄──►│     Manager          │◄──►│   (br0, br1,    │
│                     │    │                      │    │    br2, ...)    │
└─────────────────────┘    └──────────────────────┘    └─────────────────┘
         │                           │                           │
         │                           │                           │
    gRPC Sockets               Bridge Device                 VDUSE Ports
  /var/lib/kubelet/             Managers                  (created on-demand)
   device-plugins/               Per Bridge                      │
                                                                 │
                                                        ┌─────────────────┐
                                                        │   vDPA Bus      │
                                                        │  (vhost-vdpa    │
                                                        │   devices)      │
                                                        └─────────────────┘
```

## Resource Naming

The plugin creates a separate Kubernetes resource for each OVS bridge:

- Bridge `br0` → Resource `vduse.com/bridge-br0`
- Bridge `br1` → Resource `vduse.com/bridge-br1`
- Bridge `mybridge` → Resource `vduse.com/bridge-mybridge`

## Prerequisites

**Note**: For setting up a development environment using KinD (Kubernetes in Docker), see the comprehensive [KinD Setup Guide](kind/README.md) which includes all the prerequisites and setup instructions below.

### System Requirements

- Linux kernel 5.15+ with VDUSE support
- Kubernetes 1.20+
- Open vSwitch >=3.5 with DPDK support (required for VDUSE)
- Required kernel modules loaded
- Required tools installed

### Required Kernel Modules

```bash
# Load required modules
sudo modprobe vduse
sudo modprobe virtio_vdpa
sudo modprobe vhost_vdpa

# Make persistent across reboots
cat > /etc/modules-load.d/vduse.conf << EOL
vduse
virtio_vdpa
vhost_vdpa
EOL
```

### Required Tools

The following tools must be available on the system:

- `ovs-vsctl` - OVS management utility

Install on Ubuntu/Debian:
```bash
sudo apt-get install openvswitch-switch-dpdk
```

Install on RHEL/CentOS/Fedora:
```bash
sudo dnf install openvswitch-dpdk
```

Note: `driverctl` and `vdpa` tools are not required on the host as they're included in the device plugin container image.

**Important**: VDUSE device creation requires root privileges for vDPA bus operations and device file creation.

### OVS Configuration for VDUSE Support

Configure OVS to run as root and enable DPDK support:

```bash
# Configure OVS to run as root (required for VDUSE operations)
sudo sed -i 's/^#*OVS_USER_ID=.*/OVS_USER_ID="root:root"/' /etc/sysconfig/openvswitch

# Reload systemd to pick up the configuration change
sudo systemctl daemon-reload

# Stop OVS services
sudo systemctl stop ovs-vswitchd
sudo systemctl stop ovsdb-server

# Start OVS services with root privileges
sudo systemctl start ovsdb-server
sudo systemctl start ovs-vswitchd

# Configure DPDK support
sudo ovs-vsctl --no-wait set Open_vSwitch . other_config:dpdk-init="true"
sudo ovs-vsctl --no-wait set Open_vSwitch . other_config:userspace-tso-enable="true"

# Restart ovs-vswitchd to apply DPDK configuration
sudo systemctl restart ovs-vswitchd
```

### SELinux Configuration for OVS

**Important**: SELinux can interfere with OVS operations, especially with DPDK and VDUSE functionality. 

**For most users (Fedora, Rocky Linux, CentOS Stream, etc.)**: Use Option 2 (permissive) or Option 3 (disable) below, as SELinux policies for OpenVSwitch are not available.

**For RHEL users**: Option 1 provides proper SELinux policies.

Choose one of the following approaches:

#### Option 1: Install SELinux Policies for OpenVSwitch (RHEL Only)

**⚠️ Important**: SELinux policies for OpenVSwitch are only available on Red Hat Enterprise Linux (RHEL). Other distributions do not provide these policies.

**For Red Hat Enterprise Linux (RHEL) systems only:**
```bash
# Install SELinux policy packages for OpenVSwitch (RHEL only)
sudo yum install -y openvswitch-selinux-extra-policy

# Verify SELinux policies are loaded
sudo semodule -l | grep openvswitch

# Check SELinux status
getenforce
```

**For all other distributions (Fedora, Rocky Linux, CentOS Stream, etc.):**
The `openvswitch-selinux-extra-policy` package is not available. You must use Option 2 or Option 3 below.

If you encounter SELinux denials on RHEL, check the audit logs and create custom policies:

```bash
# Check for SELinux denials related to OVS
sudo ausearch -m avc -ts recent | grep ovs

# Generate custom policy if needed (example)
sudo ausearch -m avc -ts recent | grep ovs | audit2allow -M ovs_custom
sudo semodule -i ovs_custom.pp
```

#### Option 2: Disable SELinux (Not Recommended for Production)

**⚠️ Security Warning**: Disabling SELinux reduces system security. Only use this approach in development/testing environments.

**Note**: For most distributions (Fedora, Rocky Linux, CentOS Stream), this is the primary option since SELinux policies for OpenVSwitch are not available.

```bash
# Temporarily disable SELinux (until reboot)
sudo setenforce 0

# Permanently disable SELinux (requires reboot)
sudo sed -i 's/^SELINUX=.*/SELINUX=disabled/' /etc/selinux/config

# Verify SELinux status
getenforce  # Should show "Permissive" or "Disabled"

# To re-enable SELinux later:
# sudo sed -i 's/^SELINUX=.*/SELINUX=enforcing/' /etc/selinux/config
# sudo reboot
```

#### Option 3: Set SELinux to Permissive Mode (Recommended for Non-RHEL Systems)

As a compromise between security and functionality:

```bash
# Set SELinux to permissive mode (logs violations but doesn't block)
sudo setenforce 0
sudo sed -i 's/^SELINUX=.*/SELINUX=permissive/' /etc/selinux/config

# Verify SELinux is in permissive mode
getenforce  # Should show "Permissive"
```

#### Troubleshooting SELinux Issues

If you experience issues with OVS after configuration:

```bash
# Check if SELinux is blocking operations
sudo ausearch -m avc -ts recent | grep -i "ovs\|dpdk\|vhost"

# Check OVS processes
ps aux | grep ovs

# Verify OVS is running correctly
sudo ovs-vsctl show
sudo systemctl status openvswitch-switch

# If SELinux is blocking operations, check contexts
ls -Z /var/run/openvswitch/
ls -Z /dev/hugepages/
```

**Note on Distribution Differences:**
- **RHEL**: Has `openvswitch-selinux-extra-policy` package available
- **Fedora, Rocky Linux, CentOS Stream**: No SELinux policies available - must disable or use permissive mode
- **Ubuntu/Debian**: Different package management approach, likely no SELinux policies available

### OVS Bridge Setup

**Note**: This step is optional and can be performed after starting the device plugin. The plugin will automatically discover bridges when they become available.

Create and configure OVS bridges with DPDK datapath:

```bash
# Create bridges with netdev datapath type (required for DPDK)
sudo ovs-vsctl add-br br0 -- set bridge br0 datapath_type=netdev
sudo ovs-vsctl add-br br1 -- set bridge br1 datapath_type=netdev

# Verify bridges and datapath types
sudo ovs-vsctl list-br
sudo ovs-vsctl get bridge br0 datapath_type
sudo ovs-vsctl get bridge br1 datapath_type
```

## Installation

Deploy the device plugin:

```bash
kubectl apply -f deployments/device-plugin.yaml
```

## Usage

### Basic Usage

Request a VDUSE device from a specific bridge:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: my-vduse-app
spec:
  containers:
  - name: app
    image: my-app:latest
    resources:
      limits:
        vduse.com/bridge-br0: 1  # Request device from bridge 'br0'
      requests:
        vduse.com/bridge-br0: 1
    securityContext:
      privileged: true
      capabilities:
        add: ["SYS_ADMIN"]
```

### Multiple Bridges

Request devices from multiple bridges:

```yaml
resources:
  limits:
    vduse.com/bridge-br0: 1
    vduse.com/bridge-br1: 2
  requests:
    vduse.com/bridge-br0: 1
    vduse.com/bridge-br1: 2
```

### Environment Variables

When a pod is allocated VDUSE devices, device-specific environment variables are set for each device:

For each allocated device, environment variables are set using the pattern `VDUSE_<SANITIZED_DEVICE_ID>_<PROPERTY>`:

- `VDUSE_<DEVICE_ID>_DEVICE_ID` - Original device identifier (e.g., `br0-device-0`)
- `VDUSE_<DEVICE_ID>_VHOST_PATH` - Path to vhost-vdpa device (e.g., `/dev/vhost-vdpa-0`) 
- `VDUSE_<DEVICE_ID>_BRIDGE_NAME` - OVS bridge name (e.g., `br0`)

**Device Access**: Only the vhost-vdpa device is exposed to containers for data plane operations. The VDUSE control device and main VDUSE device are not exposed for security and isolation purposes.

**Example**: For device `br0-device-0`:
- `VDUSE_BR0_DEVICE_0_DEVICE_ID=br0-device-0`
- `VDUSE_BR0_DEVICE_0_VHOST_PATH=/dev/vhost-vdpa-0`
- `VDUSE_BR0_DEVICE_0_BRIDGE_NAME=br0`

**Multiple devices**: When multiple devices are allocated, each gets its own set of environment variables with unique prefixes.

## Device Lifecycle

### Allocation Process

When a pod requests a VDUSE device:

1. **Validation** - Check that the specified bridge exists
2. **OVS Port Creation** - Create VDUSE port in the bridge:
   ```bash
   ovs-vsctl add-port br0 vdusebr01 -- set Interface vdusebr01 \
     type=dpdkvhostuserclient options:vhost-server-path=/dev/vduse/vdusebr01
   ```
3. **vDPA Attachment** - Attach device to vDPA bus:
   ```bash
   vdpa dev add name vdusebr01 mgmtdev vduse
   driverctl -b vdpa set-override vdusebr01 vhost_vdpa
   ```
4. **Device Mounting** - Mount devices into the pod container

### Cleanup Process

When a pod is deleted:

1. **Pod Detection** - Pod watcher detects deletion
2. **Device Cleanup** - For each allocated device:
   - Remove from vDPA bus: `vdpa dev del <device>`
   - Remove OVS port: `ovs-vsctl del-port <bridge> <device>`
3. **Resource Release** - Mark resources as available

## Monitoring

### Check Available Resources

```bash
# Check node resources
kubectl describe nodes | grep -A 10 "Allocatable:"

# Look for resources like:
#   vduse.com/bridge-br0: 50
#   vduse.com/bridge-br1: 50
```

### Check Device Plugin Status

```bash
# Check device plugin pods
kubectl get pods -n kube-system -l app=vduse-device-plugin

# Check logs
kubectl logs -n kube-system -l app=vduse-device-plugin --tail=100

# Check specific bridge
kubectl logs -n kube-system -l app=vduse-device-plugin | grep "bridge-br0"
```

### Check OVS State

```bash
# List bridges
sudo ovs-vsctl list-br

# List ports on a bridge
sudo ovs-vsctl list-ports br0

# Show bridge details
sudo ovs-vsctl show
```

### Identify VDUSE Device Plugin Managed Ports

The device plugin automatically adds an `external_ids` property to identify VDUSE ports it manages. This allows you to easily distinguish plugin-managed ports from other ports on the bridge.

```bash
# Show all ports with their external_ids
sudo ovs-vsctl --columns=name,external_ids list Interface

# Find ports managed by the VDUSE device plugin
sudo ovs-vsctl --columns=name,external_ids list Interface | grep "vduse-device-plugin-device-id"

# Get the device ID for a specific port
sudo ovs-vsctl get Interface <port-name> external_ids:vduse-device-plugin-device-id
```

**Example output:**
```bash
$ sudo ovs-vsctl --columns=name,external_ids list Interface
name                : "vd1a2b1"
external_ids        : {vduse-device-plugin-device-id="vd1a2b1"}

name                : "vd1a2b2"  
external_ids        : {vduse-device-plugin-device-id="vd1a2b2"}
```

This feature enables administrators to:
- **Track device allocation**: Identify which ports are managed by the device plugin
- **Debugging**: Correlate OVS ports with allocated Kubernetes devices
- **Monitoring**: Filter monitoring to only include plugin-managed ports
- **Automation**: Script operations that need to distinguish between port types

### Device State Restoration

The device plugin automatically restores its knowledge of allocated devices when it starts up by:

1. **Discovering existing VDUSE ports** on each OVS bridge that have the device plugin's external_ids marker
2. **Extracting original configuration** from OVS port options (device paths, vhost server paths)
3. **Reconstructing device state** by correlating OVS ports with their corresponding vDPA/vhost devices
4. **Graceful recovery** from restarts without losing track of allocated devices

**Note**: If a device's vhost path cannot be determined during restoration (e.g., after a system reboot where vDPA devices haven't been recreated), that device will be skipped during restoration. The OVS port will remain but won't be tracked as allocated until the pod using it is restarted.

### Check vDPA Devices

```bash
# List vDPA devices
sudo vdpa dev show

# Show device details
sudo vdpa dev show <device-name>
```

## Configuration

### Pool Size

The default pool size is 50 virtual devices per bridge. This can be modified by changing the `DefaultPoolSize` constant in `pkg/deviceplugin/constants.go`.

### Dynamic Pool Expansion

**New in v1.0.0**: The device plugin now supports dynamic pool expansion to automatically increase the number of available virtual devices as allocation pressure increases.

#### How Dynamic Expansion Works

The plugin monitors allocation pressure every 30 seconds and automatically expands the pool when:

1. **Allocation threshold is exceeded** (default: 80% of pool is allocated)
2. **Pool hasn't reached maximum size** (default: 500 devices)
3. **Cooldown period has passed** (default: 60 seconds since last expansion)

When expansion triggers, the pool size increases by a configurable percentage (default: 50%) with minimum and maximum increment constraints.

#### Configuration via Environment Variables

Dynamic expansion can be configured using the following environment variables:

| Environment Variable | Default | Description |
|---------------------|---------|-------------|
| `VDUSE_DEFAULT_POOL_SIZE` | `50` | Initial pool size per bridge |
| `VDUSE_EXPANSION_ENABLED` | `true` | Enable/disable dynamic expansion |
| `VDUSE_EXPANSION_THRESHOLD_PERCENT` | `80` | Allocation percentage that triggers expansion |
| `VDUSE_EXPANSION_INCREMENT_PERCENT` | `50` | Percentage increase during expansion |
| `VDUSE_EXPANSION_INCREMENT_MIN` | `25` | Minimum devices to add per expansion |
| `VDUSE_EXPANSION_INCREMENT_MAX` | `100` | Maximum devices to add per expansion |
| `VDUSE_MAX_POOL_SIZE` | `500` | Maximum allowed pool size |
| `VDUSE_EXPANSION_COOLDOWN_SECONDS` | `60` | Minimum time between expansions |

#### Example Configuration

To configure custom expansion behavior:

```bash
# In DaemonSet deployment
env:
- name: VDUSE_DEFAULT_POOL_SIZE
  value: "100"
- name: VDUSE_EXPANSION_THRESHOLD_PERCENT
  value: "90"
- name: VDUSE_EXPANSION_INCREMENT_MIN
  value: "50"
- name: VDUSE_MAX_POOL_SIZE
  value: "1000"
- name: VDUSE_EXPANSION_COOLDOWN_SECONDS
  value: "120"
```

#### Expansion Behavior Example

With default settings:
- **Initial pool**: 50 devices
- **First expansion**: Triggered at 40/50 allocated (80%), expands to 75 devices (+25, min increment)
- **Second expansion**: Triggered at 60/75 allocated (80%), expands to 112 devices (+37, 50% of 75)
- **Third expansion**: Triggered at 90/112 allocated (80%), expands to 168 devices (+56, 50% of 112)

#### Monitoring Pool Status

The plugin logs pool statistics and expansion events:

```
INFO[2024-01-15T10:30:00Z] Expanded device pool for bridge br0: 50 -> 75 devices (+25, 40 allocated, 80% threshold)
DEBUG[2024-01-15T10:30:01Z] Pool stats for bridge br0: 40/75 allocated (53.3%), 35 available
```

#### Disabling Dynamic Expansion

To disable dynamic expansion and use a fixed pool size:

```bash
env:
- name: VDUSE_EXPANSION_ENABLED
  value: "false"
- name: VDUSE_DEFAULT_POOL_SIZE
  value: "200"  # Set a larger fixed size
```

### Bridge Detection

The plugin automatically discovers all OVS bridges. To limit which bridges are used, you can:

1. Only create bridges that should be managed by the plugin
2. Modify the bridge discovery logic in `pkg/deviceplugin/ovs.go`

## Troubleshooting

### Common Issues

1. **No bridges found**
   ```bash
   # Check if OVS is running
   sudo systemctl status openvswitch-switch
   
   # Check if bridges exist
   sudo ovs-vsctl list-br
   ```

2. **Device creation fails**
   ```bash
   # Check kernel modules
   lsmod | grep -E "(vduse|vdpa)"
   ```

3. **Permission errors**
   ```bash
   # Ensure plugin runs as root
   kubectl describe pod -n kube-system -l app=vduse-device-plugin
   ```

### Debug Commands

```bash
# Test OVS connectivity
sudo ovs-vsctl show

# Test VDUSE module
sudo ls -la /dev/vduse/

# Check device plugin logs
kubectl logs -n kube-system -l app=vduse-device-plugin -f
```

## Examples

See the following example files:

- `deployments/kind-ovs-example-pod.yaml` - Contains both single and multi-bridge examples
- `deployments/kind-example-pod.yaml` - Basic VDUSE device example

Deploy examples:

```bash
# Deploy OVS bridge example
kubectl apply -f deployments/kind-ovs-example-pod.yaml

# Check logs
kubectl logs vduse-ovs-example

# Clean up
kubectl delete -f deployments/kind-ovs-example-pod.yaml
```

## Security Considerations

- Pods require privileged security context
- Pods need `SYS_ADMIN` capability
- Device plugin runs as root
- Only trusted workloads should use VDUSE devices

## Performance Considerations

- VDUSE devices provide near-native performance
- DPDK datapath required for optimal performance
- Consider NUMA topology for device placement
- Monitor CPU usage on DPDK poll threads 