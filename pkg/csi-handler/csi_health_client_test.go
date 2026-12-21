package csi_handler

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	v1 "k8s.io/api/core/v1"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/kubernetes-csi/external-health-monitor/pkg/mock"
)

var (
	volume1 = &csi.Volume{
		VolumeId: "1",
	}

	volume2 = &csi.Volume{
		VolumeId: "2",
	}

	abnormalVolumeHealth = &csi.VolumeHealth{
		VolumeId: "1",
		HealthStatuses: []*csi.VolumeHealth_VolumeHealthEntry{
			{
				Status:  csi.VolumeHealthErrorType_INACCESSIBLE,
				Reason:  "VolumeNotFound",
				Message: "Volume not found",
			},
		},
	}

	healthyVolumeHealth = &csi.VolumeHealth{
		VolumeId:       "2",
		HealthStatuses: nil,
	}

	volumeMap = map[string]VolumeSample{
		"1": {
			Volume: volume1,
			Health: abnormalVolumeHealth,
		},
		"2": {
			Volume: volume2,
			Health: healthyVolumeHealth,
		},
	}

	abnormalConditions = []v1.VolumeHealthCondition{
		{
			Status:  v1.VolumeHealthInaccessible,
			Reason:  "VolumeNotFound",
			Message: "Volume not found",
		},
	}
)

type VolumeSample struct {
	Volume *csi.Volume
	Health *csi.VolumeHealth
}

func Test_csiHealthClient_ControllerListVolumeHealth(t *testing.T) {
	drv, csiConn := mock.StartFakeDriver(t)

	handler := NewCSIHealthClient(csiConn, 15*time.Second)
	out := &csi.ControllerListVolumeHealthResponse{
		Entries: []*csi.VolumeHealth{
			abnormalVolumeHealth,
			healthyVolumeHealth,
		},
		NextToken: "",
	}
	drv.Controller.SetListVolumeHealth(out, nil)

	tests := []struct {
		name    string
		want    map[string]*VolumeHealthResult
		wantErr bool
	}{
		{
			name: "case1",
			want: map[string]*VolumeHealthResult{
				"1": {Conditions: abnormalConditions},
				"2": {Conditions: nil},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := handler.ControllerListVolumeHealth(context.Background())
			if (err != nil) != tt.wantErr {
				t.Errorf("csiHealthClient.ControllerListVolumeHealth() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("csiHealthClient.ControllerListVolumeHealth() = %v, want %v", got, tt.want)
			}
			reqs := drv.Controller.ListVolumeHealthRequests()
			if len(reqs) != 1 {
				t.Errorf("expected exactly 1 list RPC, got %d", len(reqs))
			} else if reqs[0].GetStartingToken() != "" {
				t.Errorf("expected empty starting token, got %q", reqs[0].GetStartingToken())
			}
		})
	}
}

func Test_csiHealthClient_ControllerGetVolumeHealth(t *testing.T) {
	drv, csiConn := mock.StartFakeDriver(t)

	handler := NewCSIHealthClient(csiConn, 15*time.Second)
	tests := []struct {
		name     string
		want     *VolumeHealthResult
		volumeId string
		wantErr  bool
	}{
		{
			name:     "AbnormalCase",
			volumeId: "1",
			want:     &VolumeHealthResult{Conditions: abnormalConditions},
			wantErr:  false,
		},
		{
			name:     "HealthyCase",
			volumeId: "2",
			want:     &VolumeHealthResult{Conditions: nil},
			wantErr:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := &csi.ControllerGetVolumeHealthResponse{
				VolumeHealth: volumeMap[tt.volumeId].Health,
			}
			drv.Controller.SetGetVolumeHealth(tt.volumeId, out, nil)
			reqsBefore := len(drv.Controller.GetVolumeHealthRequests())

			got, err := handler.ControllerGetVolumeHealth(context.Background(), tt.volumeId)
			if (err != nil) != tt.wantErr {
				t.Errorf("csiHealthClient.ControllerGetVolumeHealth() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("csiHealthClient.ControllerGetVolumeHealth() = %v, want %v", got, tt.want)
			}
			reqs := drv.Controller.GetVolumeHealthRequests()
			if len(reqs) != reqsBefore+1 {
				t.Errorf("expected exactly 1 additional Get RPC, got %d", len(reqs)-reqsBefore)
			} else if reqs[len(reqs)-1].GetVolumeId() != tt.volumeId {
				t.Errorf("expected request for volume %q, got %q", tt.volumeId, reqs[len(reqs)-1].GetVolumeId())
			}
		})
	}
}

func Test_csiHealthClient_ControllerGetVolumeHealthRejectsInvalidResponse(t *testing.T) {
	drv, csiConn := mock.StartFakeDriver(t)
	handler := NewCSIHealthClient(csiConn, 15*time.Second)

	tests := []struct {
		name string
		resp *csi.ControllerGetVolumeHealthResponse
	}{
		{"missing volume health", &csi.ControllerGetVolumeHealthResponse{}},
		{"health for another volume", &csi.ControllerGetVolumeHealthResponse{VolumeHealth: mock.HealthyVolumeHealth("2")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			drv.Controller.SetGetVolumeHealth("1", tt.resp, nil)
			if got, err := handler.ControllerGetVolumeHealth(context.Background(), "1"); err == nil {
				t.Errorf("ControllerGetVolumeHealth() = %v, want an error rather than a recovery", got)
			}
		})
	}
}

func Test_mapVolumeHealthErrorType(t *testing.T) {
	tests := []struct {
		name string
		in   csi.VolumeHealthErrorType
		want v1.VolumeHealthStatusType
	}{
		{"inaccessible", csi.VolumeHealthErrorType_INACCESSIBLE, v1.VolumeHealthInaccessible},
		{"dataloss", csi.VolumeHealthErrorType_DATA_LOSS, v1.VolumeHealthDataLoss},
		{"degraded", csi.VolumeHealthErrorType_DEGRADED, v1.VolumeHealthDegraded},
		{"unknown", csi.VolumeHealthErrorType_UNKNOWN_VOLUME_HEALTH_TYPE, v1.VolumeHealthUnknown},
		{"future", csi.VolumeHealthErrorType(99), v1.VolumeHealthUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mapVolumeHealthErrorType(tt.in); got != tt.want {
				t.Errorf("mapVolumeHealthErrorType(%v) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func Test_volumeHealthToResultMapsUnknownEntries(t *testing.T) {
	mixed := &csi.VolumeHealth{
		VolumeId: "1",
		HealthStatuses: []*csi.VolumeHealth_VolumeHealthEntry{
			{Status: csi.VolumeHealthErrorType_DEGRADED, Reason: "SlowIO"},
			{Status: csi.VolumeHealthErrorType(99), Reason: "MultipathLoss", Message: "1 of 4 paths down"},
			{Status: csi.VolumeHealthErrorType_UNKNOWN_VOLUME_HEALTH_TYPE, Reason: "Unset"},
		},
	}
	got := volumeHealthToResult(mixed)
	want := &VolumeHealthResult{
		Conditions: []v1.VolumeHealthCondition{
			{Status: v1.VolumeHealthDegraded, Reason: "SlowIO"},
			{Status: v1.VolumeHealthUnknown, Reason: "MultipathLoss", Message: "1 of 4 paths down"},
			{Status: v1.VolumeHealthUnknown, Reason: "Unset"},
		},
		// Enum values without a name in this build surface as the decimal number.
		UnknownStatuses: []string{"99", "UNKNOWN_VOLUME_HEALTH_TYPE"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("volumeHealthToResult() = %+v, want %+v", got, want)
	}
}

// Each case would otherwise make the API server reject the whole PVC status patch.
func Test_volumeHealthToResultSanitizesEntries(t *testing.T) {
	entry := func(status csi.VolumeHealthErrorType, reason, message string) *csi.VolumeHealth_VolumeHealthEntry {
		return &csi.VolumeHealth_VolumeHealthEntry{Status: status, Reason: reason, Message: message}
	}
	// One byte over the limit, in the middle of a 3-byte rune.
	longMessage := strings.Repeat("a", maxMessageLen-2) + "€"
	limitMessage := strings.Repeat("a", maxMessageLen)

	tests := []struct {
		name    string
		entries []*csi.VolumeHealth_VolumeHealthEntry
		want    []v1.VolumeHealthCondition
	}{
		{
			name: "invalid reasons are replaced",
			entries: []*csi.VolumeHealth_VolumeHealthEntry{
				entry(csi.VolumeHealthErrorType_DEGRADED, "", ""),
				entry(csi.VolumeHealthErrorType_INACCESSIBLE, "Not Found", ""),
				entry(csi.VolumeHealthErrorType_DATA_LOSS, strings.Repeat("A", maxReasonLen+1), ""),
			},
			want: []v1.VolumeHealthCondition{
				{Status: v1.VolumeHealthDegraded, Reason: invalidReason},
				{Status: v1.VolumeHealthInaccessible, Reason: invalidReason},
				{Status: v1.VolumeHealthDataLoss, Reason: invalidReason},
			},
		},
		{
			name: "duplicates after mapping keep the first entry",
			entries: []*csi.VolumeHealth_VolumeHealthEntry{
				entry(csi.VolumeHealthErrorType_DEGRADED, "SlowIO", "first"),
				entry(csi.VolumeHealthErrorType_DEGRADED, "SlowIO", "second"),
				entry(csi.VolumeHealthErrorType(98), "New", "a"),
				entry(csi.VolumeHealthErrorType(99), "New", "b"),
				entry(csi.VolumeHealthErrorType_DEGRADED, "bad reason", ""),
				entry(csi.VolumeHealthErrorType_DEGRADED, "", ""),
			},
			want: []v1.VolumeHealthCondition{
				{Status: v1.VolumeHealthDegraded, Reason: "SlowIO", Message: "first"},
				{Status: v1.VolumeHealthUnknown, Reason: "New", Message: "a"},
				{Status: v1.VolumeHealthDegraded, Reason: invalidReason},
			},
		},
		{
			name: "long messages are truncated at a rune boundary",
			entries: []*csi.VolumeHealth_VolumeHealthEntry{
				entry(csi.VolumeHealthErrorType_DEGRADED, "SlowIO", longMessage),
				entry(csi.VolumeHealthErrorType_DEGRADED, "AtLimit", limitMessage),
			},
			want: []v1.VolumeHealthCondition{
				{Status: v1.VolumeHealthDegraded, Reason: "SlowIO", Message: strings.Repeat("a", maxMessageLen-2)},
				{Status: v1.VolumeHealthDegraded, Reason: "AtLimit", Message: limitMessage},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := volumeHealthToResult(&csi.VolumeHealth{VolumeId: "1", HealthStatuses: tt.entries})
			if !reflect.DeepEqual(got.Conditions, tt.want) {
				t.Errorf("conditions = %+v, want %+v", got.Conditions, tt.want)
			}
		})
	}

	t.Run("conditions are capped in driver order", func(t *testing.T) {
		// Descending, so the driver's order differs from sorted order.
		var entries []*csi.VolumeHealth_VolumeHealthEntry
		for i := maxHealthConditions + 3; i >= 0; i-- {
			entries = append(entries, entry(csi.VolumeHealthErrorType_DEGRADED, fmt.Sprintf("Reason%02d", i), ""))
		}
		got := volumeHealthToResult(&csi.VolumeHealth{VolumeId: "1", HealthStatuses: entries}).Conditions
		if len(got) != maxHealthConditions {
			t.Fatalf("got %d conditions, want %d", len(got), maxHealthConditions)
		}
		if got[maxHealthConditions-1].Reason != "Reason04" {
			t.Errorf("last kept condition = %q, want the 16th reported one", got[maxHealthConditions-1].Reason)
		}
	})
}

// Guards against reintroducing a single deadline around a whole listing
// cycle: every page and every get must get a fresh per-RPC deadline.
func Test_csiHealthClient_PerRPCDeadlines(t *testing.T) {
	drv, csiConn := mock.StartFakeDriver(t)
	handler := NewCSIHealthClient(csiConn, 15*time.Second)

	page1 := &csi.ControllerListVolumeHealthResponse{
		Entries:   []*csi.VolumeHealth{abnormalVolumeHealth},
		NextToken: "page-2",
	}
	page2 := &csi.ControllerListVolumeHealthResponse{
		Entries: []*csi.VolumeHealth{healthyVolumeHealth},
	}
	drv.Controller.SetListVolumeHealthPages(page1, page2)
	drv.Controller.SetGetVolumeHealth("1", &csi.ControllerGetVolumeHealthResponse{VolumeHealth: abnormalVolumeHealth}, nil)

	got, err := handler.ControllerListVolumeHealth(context.Background())
	if err != nil {
		t.Fatalf("ControllerListVolumeHealth() error = %v", err)
	}
	want := map[string]*VolumeHealthResult{
		"1": {Conditions: abnormalConditions},
		"2": {Conditions: nil},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ControllerListVolumeHealth() = %v, want %v", got, want)
	}

	if _, err := handler.ControllerGetVolumeHealth(context.Background(), "1"); err != nil {
		t.Fatalf("ControllerGetVolumeHealth() error = %v", err)
	}

	listDeadlines := drv.Controller.ListVolumeHealthDeadlines()
	if len(listDeadlines) != 2 {
		t.Fatalf("expected 2 list pages, got %d", len(listDeadlines))
	}
	getDeadlines := drv.Controller.GetVolumeHealthDeadlines()
	if len(getDeadlines) != 1 {
		t.Fatalf("expected 1 get request, got %d", len(getDeadlines))
	}
	for i, d := range append(listDeadlines, getDeadlines...) {
		if d.IsZero() {
			t.Errorf("request %d carried no deadline", i)
		}
	}
	if !listDeadlines[1].After(listDeadlines[0]) {
		t.Errorf("second page must get a fresh deadline, got %v then %v", listDeadlines[0], listDeadlines[1])
	}
	if !getDeadlines[0].After(listDeadlines[1]) {
		t.Errorf("get must not inherit the list deadline, got %v after %v", getDeadlines[0], listDeadlines[1])
	}
}
