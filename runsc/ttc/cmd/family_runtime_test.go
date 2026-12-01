// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"testing"

	ttcbundle "gvisor.dev/gvisor/runsc/ttc/bundle"
)

func TestFamilyRuntimeLive(t *testing.T) {
	family := func(branches ...ttcbundle.BranchInfo) ttcbundle.ContainerInfo {
		return ttcbundle.ContainerInfo{Branches: branches}
	}
	for _, tc := range []struct {
		name    string
		info    ttcbundle.ContainerInfo
		removed string
		node    string
		want    bool
	}{
		{"a peer runs", family(ttcbundle.BranchInfo{ID: "main", State: "running"}, ttcbundle.BranchInfo{ID: "f1", State: "exited"}), "f1", "", true},
		{"a peer is paused", family(ttcbundle.BranchInfo{ID: "main", State: "paused"}, ttcbundle.BranchInfo{ID: "f1", State: "exited"}), "f1", "", true},
		{"only the removed branch ran", family(ttcbundle.BranchInfo{ID: "main", State: "stopped"}, ttcbundle.BranchInfo{ID: "f1", State: "running"}), "f1", "", false},
		{"every peer is down", family(ttcbundle.BranchInfo{ID: "main", State: "dehydrated"}, ttcbundle.BranchInfo{ID: "f2", State: "exited"}), "f1", "", false},
		{"the running peer is on another node", family(ttcbundle.BranchInfo{ID: "main", State: "running", NodeID: "n2"}), "f1", "n1", false},
		{"the running peer is on this node", family(ttcbundle.BranchInfo{ID: "main", State: "running", NodeID: "n1"}), "f1", "n1", true},
	} {
		if got := familyRuntimeLive(tc.info, tc.removed, tc.node); got != tc.want {
			t.Errorf("%s: familyRuntimeLive = %v, want %v", tc.name, got, tc.want)
		}
	}
}
