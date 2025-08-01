# Documentation

This directory contains comprehensive documentation for the VDUSE Device Plugin project.

## General Documentation

### [Tutorial](TUTORIAL.md)
Complete step-by-step tutorial covering installation, configuration, and usage of the VDUSE Device Plugin. Includes examples for different deployment scenarios, advanced configuration options, and SELinux configuration for OpenVSwitch operations. **Note**: SELinux policies for OVS are only available on RHEL.

### [Admission Controller](ADMISSION_CONTROLLER.md)
Documentation for the webhook-based admission controller that provides automatic labeling and device allocation management for Kubernetes pods using VDUSE devices.

## KinD Development Setup

The `kind/` directory contains everything needed for local development and testing using Kubernetes in Docker (KinD).

### [KinD Setup Guide](kind/KIND_SETUP.md)
Comprehensive guide for setting up a local KinD cluster for VDUSE Device Plugin development. Covers:
- Cluster setup with Podman on Fedora
- Building and deploying the device plugin
- Testing device allocation with example pods
- Two deployment approaches (standard and internal registry)
- Troubleshooting common issues

### [Internal Registry Setup](kind/INTERNAL_REGISTRY_SETUP.md)
Detailed instructions for setting up a self-contained development environment with an internal container registry. This approach enables faster iteration during development by eliminating external dependencies.

### KinD Configuration Files

- [`kind-config.yaml`](kind/kind-config.yaml) - Standard KinD cluster configuration
- [`kind-config-internal.yaml`](kind/kind-config-internal.yaml) - KinD configuration with internal registry support

## Quick Navigation

- **Getting Started**: Start with the main [README.md](../README.md) for project overview
- **Development**: Use [KinD Setup Guide](kind/KIND_SETUP.md) for local development
- **Production**: Follow the [Tutorial](TUTORIAL.md) for production deployments
- **Advanced Features**: See [Admission Controller](ADMISSION_CONTROLLER.md) for webhook functionality

## Related Files

- Main project documentation: [`../README.md`](../README.md)
- Deployment manifests: [`../deployments/`](../deployments/)
- Build scripts: [`../scripts/`](../scripts/) 