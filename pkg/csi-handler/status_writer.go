package csi_handler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/client-go/util/retry"
	"k8s.io/klog/v2"
)

const fieldManager = "csi-external-health-monitor-controller"

// Written when a health-capable driver reports no adverse condition, because
// an empty list means that no health information is available. These are the
// values the kubelet writes for node-reported health.
func healthyConditions() []v1.VolumeHealthCondition {
	return []v1.VolumeHealthCondition{{
		Status:  v1.VolumeHealthHealthy,
		Reason:  "VolumeHealthy",
		Message: "Volume is healthy",
	}}
}

// Empty desired conditions clear the field.
//
// The returned bool is false if the API server dropped the write (see healthFeature).
func (checker *PVHealthConditionChecker) patchPVCHealthStatus(
	ctx context.Context,
	pvc *v1.PersistentVolumeClaim,
	desired []v1.VolumeHealthCondition,
) (bool, error) {
	if len(desired) > 0 && pvc.Status.HealthStatus == nil && checker.healthFeature.disabled() {
		return false, nil
	}

	ctx, cancel := context.WithTimeout(ctx, checker.timeout)
	defer cancel()

	desired = normalizeConditions(desired)

	pvcs := checker.k8sClient.CoreV1().PersistentVolumeClaims(pvc.Namespace)
	var updated *v1.PersistentVolumeClaim
	var addsField bool
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := pvcs.Get(ctx, pvc.Name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if pvc.UID != "" && current.UID != pvc.UID {
			return fmt.Errorf("PVC %s/%s changed UID from %s to %s while updating health status", pvc.Namespace, pvc.Name, pvc.UID, current.UID)
		}
		if current.Spec.VolumeName != pvc.Spec.VolumeName {
			return fmt.Errorf("PVC %s/%s changed binding from PV %q to %q while updating health status", pvc.Namespace, pvc.Name, pvc.Spec.VolumeName, current.Spec.VolumeName)
		}
		addsField = len(desired) > 0 && current.Status.HealthStatus == nil

		var healthStatus *v1.VolumeHealthStatus
		if len(desired) > 0 {
			if conditionsEqual(pvcHealthConditions(current), desired) {
				updated = current
				return nil
			}
			healthStatus = &v1.VolumeHealthStatus{
				HealthConditions:   desired,
				LastTransitionTime: metav1.Now(),
			}
		} else if current.Status.HealthStatus == nil {
			updated = current
			return nil
		}

		data, err := createHealthStatusPatch(current, healthStatus)
		if err != nil {
			return err
		}

		updated, err = pvcs.Patch(
			ctx,
			pvc.Name,
			types.StrategicMergePatchType,
			data,
			metav1.PatchOptions{FieldManager: fieldManager},
			"status",
		)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("failed to patch health status for PVC %s/%s: %w", pvc.Namespace, pvc.Name, err)
	}

	if !addsField {
		// Only a write that adds the field can be dropped.
		return true, nil
	}
	if updated.Status.HealthStatus == nil {
		checker.recordDroppedStatusWrite()
		if checker.healthFeature.markDisabled() {
			klog.FromContext(ctx).Info("The API server dropped the healthStatus field, the CSIVolumeHealth feature gate appears to be disabled; health status will not be visible on PVCs", "pvc", klog.KObj(pvc), "retryInterval", droppedFieldRetryInterval)
		}
		return false, nil
	}
	if checker.healthFeature.markEnabled() {
		klog.FromContext(ctx).Info("The API server is persisting the healthStatus field again", "pvc", klog.KObj(pvc))
	}
	return true, nil
}

func createHealthStatusPatch(current *v1.PersistentVolumeClaim, healthStatus *v1.VolumeHealthStatus) ([]byte, error) {
	oldData, err := json.Marshal(v1.PersistentVolumeClaim{Status: current.Status})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal current PVC status: %w", err)
	}

	newStatus := current.Status
	newStatus.HealthStatus = healthStatus
	newData, err := json.Marshal(v1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{UID: current.UID, ResourceVersion: current.ResourceVersion},
		Status:     newStatus,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal new PVC status: %w", err)
	}

	patch, err := strategicpatch.CreateTwoWayMergePatch(oldData, newData, v1.PersistentVolumeClaim{})
	if err != nil {
		return nil, fmt.Errorf("failed to create health status patch: %w", err)
	}
	return patch, nil
}

func pvcHealthConditions(pvc *v1.PersistentVolumeClaim) []v1.VolumeHealthCondition {
	if pvc == nil || pvc.Status.HealthStatus == nil {
		return nil
	}
	return normalizeConditions(pvc.Status.HealthStatus.HealthConditions)
}

// normalizeConditions returns a stable-sorted copy so equality comparison and patch output are deterministic.
func normalizeConditions(in []v1.VolumeHealthCondition) []v1.VolumeHealthCondition {
	if len(in) == 0 {
		return nil
	}
	out := make([]v1.VolumeHealthCondition, len(in))
	copy(out, in)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Status != out[j].Status {
			return out[i].Status < out[j].Status
		}
		return out[i].Reason < out[j].Reason
	})
	return out
}

// Ignores messages, like the kubelet does. Inputs must be normalized first.
func conditionsEqual(a, b []v1.VolumeHealthCondition) bool {
	return slices.EqualFunc(a, b, func(x, y v1.VolumeHealthCondition) bool {
		return x.Status == y.Status && x.Reason == y.Reason
	})
}

func hasAdverseConditions(conditions []v1.VolumeHealthCondition) bool {
	for _, c := range conditions {
		if c.Status != v1.VolumeHealthHealthy {
			return true
		}
	}
	return false
}
