/*
Copyright 2026 The Kubernetes Authors.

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
	"sync/atomic"
	"time"
)

const droppedFieldRetryInterval = 5 * time.Minute

// healthFeature infers whether the API server's CSIVolumeHealth feature gate is
// enabled. When it is disabled, the API server accepts a patch that adds
// healthStatus to a PVC but silently drops the field.
type healthFeature struct {
	droppedAt atomic.Pointer[time.Time]
}

// disabled returns false again after droppedFieldRetryInterval, so that the next
// write can detect that the gate was enabled.
func (f *healthFeature) disabled() bool {
	droppedAt := f.droppedAt.Load()
	return droppedAt != nil && time.Since(*droppedAt) < droppedFieldRetryInterval
}

// markDisabled returns true if the feature was not already marked disabled.
func (f *healthFeature) markDisabled() bool {
	now := time.Now()
	return f.droppedAt.Swap(&now) == nil
}

// markEnabled returns true if the feature was marked disabled.
func (f *healthFeature) markEnabled() bool {
	return f.droppedAt.Swap(nil) != nil
}
