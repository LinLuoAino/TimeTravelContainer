// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sys

import (
	"fmt"
	"strconv"

	"gvisor.dev/gvisor/pkg/context"
	"gvisor.dev/gvisor/pkg/cputopology"
	"gvisor.dev/gvisor/pkg/sentry/fsimpl/kernfs"
)

// cacheLevel describes one of a CPU's caches, as Linux's sysfs does under
// /sys/devices/system/cpu/cpu*/cache/index* (drivers/base/cacheinfo.c).
type cacheLevel struct {
	level      uint32
	typ        string
	lineSize   uint32
	ways       uint32
	partitions uint32
	sets       uint32
	size       uint64
}

// cacheIndexInos is how many inodes the directory of a cache holds: itself
// and its nine files.
const cacheIndexInos = 10

// cacheInodes returns how many inodes a CPU's cache directory holds with n
// caches: none without caches, as builds before saved, else itself and its
// caches'.
func cacheInodes(n int) uint64 {
	if n == 0 {
		return 0
	}
	return 1 + uint64(n)*cacheIndexInos
}

// cacheDir returns the cache directory of a CPU, numbered from ino, with
// caches, of which those of each level are shared by the CPUs sharing gives,
// of n.
func (d *cpusDir) cacheDir(ctx context.Context, caches []cacheLevel, sharing func(level uint32) []int, n uint, ino uint64) kernfs.Inode {
	indexes := make(map[string]kernfs.Inode, len(caches))
	for i, c := range caches {
		base := ino + 1 + uint64(i)*cacheIndexInos
		file := func(off uint64, data string) kernfs.Inode {
			return d.fs.newStaticFileWithIno(ctx, d.owner, base+off, defaultSysMode, data+"\n")
		}
		cpus := sharing(c.level)
		indexes[fmt.Sprintf("index%d", i)] = d.fs.newDirWithIno(ctx, d.owner, base, map[string]kernfs.Inode{
			"level":                   file(1, strconv.FormatUint(uint64(c.level), 10)),
			"type":                    file(2, c.typ),
			"size":                    file(3, strconv.FormatUint(c.size>>10, 10)+"K"),
			"coherency_line_size":     file(4, strconv.FormatUint(uint64(c.lineSize), 10)),
			"ways_of_associativity":   file(5, strconv.FormatUint(uint64(c.ways), 10)),
			"number_of_sets":          file(6, strconv.FormatUint(uint64(c.sets), 10)),
			"physical_line_partition": file(7, strconv.FormatUint(uint64(c.partitions), 10)),
			"shared_cpu_map":          file(8, cpuMaskString(cpus, n)),
			"shared_cpu_list":         file(9, cputopology.FormatCPUList(cpus)),
		})
	}
	return d.fs.newDirWithIno(ctx, d.owner, ino, indexes)
}

// cachesOf returns the caches that d's CPUs' directories show: those that the
// sandbox's CPUID describes, as many as d numbered inodes for.
func (d *cpusDir) cachesOf(caches []cacheLevel) []cacheLevel {
	if d.cacheInos == 0 {
		return nil
	}
	return caches[:min(len(caches), int((d.cacheInos-1)/cacheIndexInos))]
}
