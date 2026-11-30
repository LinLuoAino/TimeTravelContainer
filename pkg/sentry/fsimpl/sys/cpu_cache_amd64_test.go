// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build amd64

package sys

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"gvisor.dev/gvisor/pkg/cpuid"
)

// intelLeaf4 encodes a cache as CPUID leaf 4 does.
func intelLeaf4(typ, level, lineSize, partitions, ways, sets uint32) cpuid.Out {
	return cpuid.Out{
		Eax: typ | level<<5 | 1<<8,
		Ebx: (lineSize - 1) | (partitions-1)<<12 | (ways-1)<<22,
		Ecx: sets - 1,
	}
}

// The caches of a CPU are those its CPUID describes, as Linux lists them: on
// Intel each subleaf of leaf 4 in turn, on AMD the L1, L2 and L3 leaves.
func TestCPUCaches(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    cpuid.Static
		want []cacheLevel
	}{
		{
			// A Xeon Platinum 8488C.
			name: "intel",
			s: cpuid.Static{
				{Eax: 0}:         {Eax: 0x1f, Ebx: 0x756e6547, Edx: 0x49656e69, Ecx: 0x6c65746e},
				{Eax: 4, Ecx: 0}: intelLeaf4(1, 1, 64, 1, 12, 64),
				{Eax: 4, Ecx: 1}: intelLeaf4(2, 1, 64, 1, 8, 64),
				{Eax: 4, Ecx: 2}: intelLeaf4(3, 2, 64, 1, 16, 2048),
				{Eax: 4, Ecx: 3}: intelLeaf4(3, 3, 64, 1, 15, 114688),
			},
			want: []cacheLevel{
				{level: 1, typ: "Data", lineSize: 64, ways: 12, partitions: 1, sets: 64, size: 48 << 10},
				{level: 1, typ: "Instruction", lineSize: 64, ways: 8, partitions: 1, sets: 64, size: 32 << 10},
				{level: 2, typ: "Unified", lineSize: 64, ways: 16, partitions: 1, sets: 2048, size: 2 << 20},
				{level: 3, typ: "Unified", lineSize: 64, ways: 15, partitions: 1, sets: 114688, size: 107520 << 10},
			},
		},
		{
			// Whose L3 defers its associativity to leaf 0x8000001d, as Zen's
			// do.
			name: "amd",
			s: cpuid.Static{
				{Eax: 0}:          {Eax: 0x10, Ebx: 0x68747541, Edx: 0x69746e65, Ecx: 0x444d4163},
				{Eax: 0x80000000}: {Eax: 0x80000021},
				{Eax: 0x80000005}: {Ecx: 32<<24 | 8<<16 | 1<<8 | 64, Edx: 32<<24 | 8<<16 | 1<<8 | 64},
				{Eax: 0x80000006}: {Ecx: 1024<<16 | 0x8<<12 | 1<<8 | 64, Edx: 64<<18 | 0x9<<12 | 1<<8 | 64},
			},
			want: []cacheLevel{
				{level: 1, typ: "Data", lineSize: 64, ways: 8, partitions: 1, sets: 64, size: 32 << 10},
				{level: 1, typ: "Instruction", lineSize: 64, ways: 8, partitions: 1, sets: 64, size: 32 << 10},
				{level: 2, typ: "Unified", lineSize: 64, ways: 16, partitions: 1, sets: 1024, size: 1 << 20},
				{level: 3, typ: "Unified", lineSize: 64, ways: 16, partitions: 1, sets: 32768, size: 32 << 20},
			},
		},
		{
			name: "none",
			s:    cpuid.Static{{Eax: 0}: {Eax: 0x1f, Ebx: 0x756e6547, Edx: 0x49656e69, Ecx: 0x6c65746e}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := cpuCaches(tc.s.ToFeatureSet())
			if diff := cmp.Diff(tc.want, got, cmp.AllowUnexported(cacheLevel{})); diff != "" {
				t.Errorf("cpuCaches: -want +got:\n%s", diff)
			}
		})
	}
}
