/*
Copyright 2020 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package csi_handler

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	v1 "k8s.io/api/core/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"

	"google.golang.org/grpc"

	"github.com/container-storage-interface/spec/lib/go/csi"
)

var _ CSIHealthClient = &csiHealthClient{}

type csiHealthClient struct {
	controllerClient csi.ControllerClient
	// timeout bounds each individual CSI RPC, not a whole reconciliation cycle.
	timeout time.Duration
}

func NewCSIHealthClient(conn *grpc.ClientConn, timeout time.Duration) CSIHealthClient {
	return &csiHealthClient{
		controllerClient: csi.NewControllerClient(conn),
		timeout:          timeout,
	}
}

// Limits enforced by the API server on pvc.status.healthStatus.healthConditions.
const (
	maxHealthConditions = 16
	maxReasonLen        = 256
	maxMessageLen       = 1024
)

// invalidReason replaces a driver reason the API server would reject, since
// one rejected reason fails the whole status patch. The kubelet uses the same
// value for node-reported health.
const invalidReason = "InvalidDriverReason"

type VolumeHealthResult struct {
	// Conditions are the adverse conditions the driver reported, ready to be
	// written to the PVC. Empty means the driver reported none.
	Conditions []v1.VolumeHealthCondition
	// UnknownStatuses are the raw CSI values of entries mapped to Unknown.
	UnknownStatuses []string
}

// A volume absent from the returned map was not reported in this list cycle (distinct from
// present-but-empty, which means healthy); the caller can resolve absence with ControllerGetVolumeHealth.
func (client *csiHealthClient) ControllerListVolumeHealth(ctx context.Context) (map[string]*VolumeHealthResult, error) {
	p := map[string]*VolumeHealthResult{}

	token := ""
	for {
		rsp, err := client.listVolumeHealthPage(ctx, token)
		if err != nil {
			return nil, fmt.Errorf("list volume health: %w", err)
		}

		for _, vh := range rsp.GetEntries() {
			p[vh.GetVolumeId()] = volumeHealthToResult(vh)
		}

		token = rsp.GetNextToken()
		if len(token) == 0 {
			break
		}
	}
	return p, nil
}

// Each page gets its own deadline so a large paginated listing is not
// squeezed into a single timeout.
func (client *csiHealthClient) listVolumeHealthPage(ctx context.Context, token string) (*csi.ControllerListVolumeHealthResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, client.timeout)
	defer cancel()
	return client.controllerClient.ControllerListVolumeHealth(ctx, &csi.ControllerListVolumeHealthRequest{
		StartingToken: token,
	})
}

// A non-error response with no health statuses is the explicit recovery signal and yields
// an empty (healthy) result.
func (client *csiHealthClient) ControllerGetVolumeHealth(ctx context.Context, volumeID string) (*VolumeHealthResult, error) {
	ctx, cancel := context.WithTimeout(ctx, client.timeout)
	defer cancel()
	res, err := client.controllerClient.ControllerGetVolumeHealth(ctx, &csi.ControllerGetVolumeHealthRequest{
		VolumeId: volumeID,
	})
	if err != nil {
		// A failed RPC is not a recovery; let the caller leave stored conditions in place.
		return nil, err
	}

	// volume_health is REQUIRED, so a missing one is a driver error, not a recovery.
	vh := res.GetVolumeHealth()
	if vh == nil {
		return nil, fmt.Errorf("ControllerGetVolumeHealth returned no volume health for volume %q", volumeID)
	}
	if vh.GetVolumeId() != volumeID {
		return nil, fmt.Errorf("ControllerGetVolumeHealth returned health for volume %q, requested %q", vh.GetVolumeId(), volumeID)
	}
	return volumeHealthToResult(vh), nil
}

// Entries are made acceptable to the API server: duplicates after mapping are
// dropped and only the first maxHealthConditions are kept.
func volumeHealthToResult(vh *csi.VolumeHealth) *VolumeHealthResult {
	type conditionKey struct {
		status v1.VolumeHealthStatusType
		reason string
	}
	result := &VolumeHealthResult{}
	seen := map[conditionKey]bool{}
	for _, entry := range vh.GetHealthStatuses() {
		if entry == nil {
			continue
		}
		status := mapVolumeHealthErrorType(entry.GetStatus())
		if status == v1.VolumeHealthUnknown {
			result.UnknownStatuses = append(result.UnknownStatuses, entry.GetStatus().String())
		}
		key := conditionKey{status: status, reason: sanitizeReason(entry.GetReason())}
		if seen[key] || len(result.Conditions) == maxHealthConditions {
			continue
		}
		seen[key] = true
		result.Conditions = append(result.Conditions, v1.VolumeHealthCondition{
			Status:  key.status,
			Reason:  key.reason,
			Message: truncateMessage(entry.GetMessage()),
		})
	}
	return result
}

// The CSI spec allows new error types; they are surfaced as Unknown so they are
// visible without anything acting on them.
func mapVolumeHealthErrorType(t csi.VolumeHealthErrorType) v1.VolumeHealthStatusType {
	switch t {
	case csi.VolumeHealthErrorType_INACCESSIBLE:
		return v1.VolumeHealthInaccessible
	case csi.VolumeHealthErrorType_DATA_LOSS:
		return v1.VolumeHealthDataLoss
	case csi.VolumeHealthErrorType_DEGRADED:
		return v1.VolumeHealthDegraded
	default:
		return v1.VolumeHealthUnknown
	}
}

func sanitizeReason(reason string) string {
	if len(reason) > maxReasonLen || len(metav1validation.IsValidConditionReason(reason)) > 0 {
		return invalidReason
	}
	return reason
}

// Cuts at a rune boundary so the result stays valid UTF-8.
func truncateMessage(message string) string {
	if len(message) <= maxMessageLen {
		return message
	}
	n := maxMessageLen
	for n > 0 && !utf8.RuneStart(message[n]) {
		n--
	}
	return message[:n]
}
