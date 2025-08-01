# TODO
(sorted descending by priority)

* Extend device plugin with code that finds orphaned VDUSE ports in available OVS bridges. OVS VDUSE ports are orphaned
  when they have `external-ids:vduse-device-plugin-device-id` set, but the device id is not associated with any
  Kubernetes pod -- it is not listed in the `PodSpec`'s `resources`. Docs, tests and deployments have to be updated
  accordingly.

* Extend the device plugin with code to iterate over all VDUSE ports in available OVS bridges at application startup and
  identify the device id -- `{bridgeName}-device-{index}` from `external-ids:vduse-device-plugin-device-id` -- which has
  the highest index. Use this index as the starting index when announcing "available" OVS VDUSE devices via the
  Device Plugin API's `ListAndWatch` function. Docs, tests and deployments have to be updated accordingly.

* Is a ratelimited queue in [podwatcher.go](pkg/deviceplugin/podwatcher.go) required or perhaps counterproductive?

* Ensure that the docs (`*.md`), [Makefile](Makefile) targets (?) and Go tests (`*_test.go` in [pkg](pkg/)) load all
  required kernel modules and OVS related systemd services have been started before tests are executed.

* Investigate why pod `vduse-expansion-test` in [kind-ovs-example-pod.yaml](deployments/kind-ovs-example-pod.yaml) does
  not trigger dynamic pool expansion.

* Streamline content in [README.md](README.md) and [docs/TUTORIAL.md](docs/TUTORIAL.md). For example, ensure that the
  reader will quickly discover that when the host is set up properly, it requires few commands to bring up and destroy a
  KinD cluster with an internal registry, the device plugin and example pods:

  ```
  sudo -s
  make kind-complete-internal-setup
  kubectl apply -f deployments/kind-ovs-example-pod.yaml
  kubectl logs vduse-ovs-example
  kubectl get pods -A
  kind delete cluster -name vduse-cluster
  ```

* Add a `**NOTE:**` to the docs (`*.md`) stating that when a KinD cluster with allocated VDUSE devices (e.g. OVS VDUSE
  ports) is deleted, the VDUSE devices will persist and must be manually using tools like [vduse-cli](
  https://github.com/amorenoz/govdpa/tree/vduse/cmd/vduse-cli).

* Fix broken VDUSE tests in [ovs_test.go](pkg/deviceplugin/ovs_test.go).

* Remove content related to hardware baked vDPA devices, in particular from docs (`*.md`).

* Carefully review the complete project, in particular its Go code and tests in [cmd](cmd/) and [pkg](pkg/).
