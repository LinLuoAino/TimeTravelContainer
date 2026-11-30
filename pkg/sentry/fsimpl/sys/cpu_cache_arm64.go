// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build arm64

package sys

import (
	"gvisor.dev/gvisor/pkg/cpuid"
)

// cpuCaches returns the caches that fs describes: none on arm64, whose
// feature set does not describe them.
func cpuCaches(cpuid.FeatureSet) []cacheLevel {
	return nil
}
