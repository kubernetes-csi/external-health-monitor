# Volume Health Monitor

The external health monitor is a [CSI](https://github.com/container-storage-interface/spec) sidecar that periodically checks the health of a CSI driver's volumes through the driver's controller service and records it in the `status.healthStatus` field of the bound PersistentVolumeClaims. It implements the controller side of [KEP-1432](https://github.com/kubernetes/enhancements/tree/master/keps/sig-storage/1432-volume-health-monitor).

## Requirements

- Kubernetes 1.38 or later, with the `CSIVolumeHealth` feature gate enabled on kube-apiserver. The sidecar needs no feature gate of its own.
- A CSI driver that advertises the `GET_VOLUME_HEALTH` controller capability and, optionally, `LIST_VOLUME_HEALTH`. The sidecar exits at startup otherwise.

## How it works

The sidecar runs next to the CSI controller plugin, like the external-provisioner. If the driver advertises `LIST_VOLUME_HEALTH`, the sidecar calls `ControllerListVolumeHealth` once per cycle. Otherwise, it calls `ControllerGetVolumeHealth` for each bound volume.

The driver's report replaces the conditions on the PVC:

| The driver reports | The PVC gets |
| --- | --- |
| `INACCESSIBLE`, `DATA_LOSS`, or `DEGRADED` | `Inaccessible`, `DataLoss`, or `Degraded`, with the driver's reason and message |
| A type this sidecar does not know, such as one from a newer CSI spec | `Unknown`, with the driver's reason and message |
| No conditions, or the volume is absent from the list | A single `Healthy` condition with reason `VolumeHealthy` |

A PVC without the field has no health information yet. The PVC is only patched when the set of `(status, reason)` pairs changes, so an updated message alone is not written. A failed RPC changes nothing. Because paging can skip volumes, a volume that was unhealthy and is absent from the list is confirmed with `ControllerGetVolumeHealth` before it is marked healthy.

Conditions are adjusted to the limits of the API server: duplicate `(status, reason)` pairs are dropped, at most 16 are kept, a reason that is invalid or longer than 256 bytes becomes `InvalidDriverReason`, and messages are cut to 1024 bytes.

If the `CSIVolumeHealth` feature gate is disabled, the API server accepts the write but drops the field. The sidecar logs this, counts it in `csi_volume_health_status_writes_dropped_total`, and from then on retries writes to PVCs without the field only every 5 minutes, so reporting resumes on its own once the gate is enabled.

## Compatibility

This information reflects the head of this branch.

| Compatible with CSI Version                                                                          | Container Image             |
| ----------------------------------------------------------------------------------------------------- | ----------------------------|
| [CSI Spec v1.14.0](https://github.com/container-storage-interface/spec/releases/tag/v1.14.0) | registry.k8s.io/sig-storage/csi-external-health-monitor-controller |

## Usage

External Health Monitor Controller needs to be deployed with CSI driver.

### Build && Push Image

You can run the command below in the root directory of the project.

```bash
make container GOFLAGS_VENDOR=$( [ -d vendor ] && echo '-mod=vendor' )
```

And then, you can tag and push the csi-external-health-monitor-controller image to your own image repository.

```bash
docker tag csi-external-health-monitor-controller:latest <custom-image-repo-addr>/csi-external-health-monitor-controller:<custom-image-tag>
```

### External Health Monitor Controller

```bash
cd external-health-monitor
kubectl create -f deploy/kubernetes/external-health-monitor-controller
```

You can run `kubectl get pods` command to confirm if they are deployed on your cluster successfully.

Check logs of external health monitor controller as follows:

-  `kubectl logs <leader-of-external-health-monitor-controller-container-name> -c csi-external-health-monitor-controller`

The health of each volume then shows up in its PVC, for example with `kubectl get pvc <name> -o jsonpath='{.status.healthStatus}'`.

## Command line options

### Important optional arguments that are highly recommended to be used

- `leader-election`: Enables leader election. This is useful when there are multiple replicas of the same external-health-monitor-controller running for one CSI driver. Only one of them may be active (=leader). A new leader will be re-elected when the current leader dies or becomes unresponsive for ~15 seconds.

- `leader-election-namespace <namespace>`: The namespace where the leader election resource exists. Defaults to the pod namespace if not set.

- `leader-election-lease-duration <duration>`: Duration, in seconds, that non-leader candidates will wait to force acquire leadership. Defaults to 15 seconds.

- `leader-election-renew-deadline <duration>`: Duration, in seconds, that the acting leader will retry refreshing leadership before giving up. Defaults to 10 seconds.

- `leader-election-retry-period <duration>`: Duration, in seconds, the LeaderElector clients should wait between tries of actions. Defaults to 5 seconds.

- `http-endpoint`: The TCP network address where the HTTP server for diagnostics, including metrics and leader election health check, will listen (example: `:8080` which corresponds to port 8080 on local host). The default is empty string, which means the server is disabled.

- `metrics-path`: The HTTP path where prometheus metrics will be exposed. Default is /metrics.

- `worker-threads`: Number of worker threads for running volume checker when CSI Driver supports `ControllerGetVolumeHealth`, but not `ControllerListVolumeHealth`. The default value is 10.

### Other recognized arguments

- `kubeconfig <path>`: Path to Kubernetes client configuration that the external-health-monitor-controller uses to connect to the Kubernetes API server. When omitted, default token provided by Kubernetes will be used. This option is useful only when the external-health-monitor-controller does not run as a Kubernetes pod, e.g. for debugging.

- `resync <duration>`: Internal resync interval when the monitor controller re-evaluates all existing resource objects that it was watching and tries to fulfill them. It does not affect re-tries of failed calls! It should be used only when there is a bug in Kubernetes watch logic. The default is ten minutes.

- `csiAddress <path-to-csi>`: This is the path to the CSI Driver socket inside the pod that the external-health-monitor-controller container will use to issue CSI operations (/run/csi/socket is used by default).

- `version`: Prints the current version of external-health-monitor-controller.

- `timeout <duration>`: Timeout of each call to the CSI driver and of each PVC status patch. It should be set to a value that accommodates the majority of `ControllerListVolumeHealth` pages and `ControllerGetVolumeHealth` calls. 15 seconds is used by default.

- `list-volumes-interval <duration>`: Interval of monitoring volume health condition by invoking `ControllerListVolumeHealth`. You can adjust it to change the frequency of the evaluation process. Five minutes by default if not set.

- `monitor-interval <duration>`: Interval of monitoring volume health condition when CSI Driver supports `ControllerGetVolumeHealth`, but not `ControllerListVolumeHealth`. You can adjust it to change the frequency of the evaluation process. One minute by default if not set.

- `volume-list-add-interval <duration>`: Interval of listing volumes and adding them to the queue when CSI driver supports `ControllerGetVolumeHealth`, but not `ControllerListVolumeHealth`.

- `metrics-address`: (deprecated) The TCP network address where the Prometheus metrics endpoint will run (example: :8080, which corresponds to port 8080 on local host). The default is the empty string, which means the metrics and leader election check endpoint is disabled.

- `--automaxprocs`: Automatically set the `GOMAXPROCS` environment variable to match the configured Linux container CPU quota. Defaults to false.

* [Arguments set by the `k8s.io/component-base/logs` package for klog](https://github.com/kubernetes/component-base/blob/v0.28.0-rc.0/logs/api/v1/options.go#L337-L355) are supported, such as `--v <log level>` and `--logging-format <log format>`.

## Metrics

The sidecar exposes the following metrics when `--http-endpoint` is set:

- `csi_volume_health_probe_total`: cumulative count of health probes, broken down by CSI method and result.
- `csi_volume_health_probe_duration_seconds`: health probe RPC latency, broken down by CSI method.
- `csi_controller_volume_health_status`: one series per condition status currently reported on an unhealthy volume's PVC, with value 1.
- `csi_volume_health_status_writes_dropped_total`: cumulative count of status writes dropped by the API server, which indicates the `CSIVolumeHealth` feature gate is disabled.
- `csi_volume_health_unknown_condition_total`: cumulative count of health entries observed with a CSI error type unknown to this sidecar, broken down by the raw CSI status value.

## Community, discussion, contribution, and support

Learn how to engage with the Kubernetes community on the [community page](http://kubernetes.io/community/).

You can reach the maintainers of this project at:

- [Slack](https://kubernetes.slack.com/messages/sig-storage)
- [Mailing List](https://groups.google.com/forum/#!forum/kubernetes-sig-storage)

### Code of conduct

Participation in the Kubernetes community is governed by the [Kubernetes Code of Conduct](code-of-conduct.md).
