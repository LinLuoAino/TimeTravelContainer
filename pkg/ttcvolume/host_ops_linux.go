// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package ttcvolume

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func cloneFile(source, destination *os.File, _ int, _ string) (*os.File, error) {
	if err := unix.IoctlFileClone(int(destination.Fd()), int(source.Fd())); err != nil {
		return destination, err
	}
	return destination, nil
}

func syncFileData(file *os.File) error {
	return unix.Fdatasync(int(file.Fd()))
}

func allocateFile(file *os.File, offset, length int64) error {
	return unix.Fallocate(int(file.Fd()), 0, offset, length)
}

// reserveFile reserves the host blocks of [offset, offset+length) of file
// without changing its size.
func reserveFile(file *os.File, offset, length int64) error {
	return unix.Fallocate(int(file.Fd()), unix.FALLOC_FL_KEEP_SIZE, offset, length)
}

// punchFile frees the host blocks of [offset, offset+length) of file, which
// then reads as zeroes, without changing its size. It fails with EOPNOTSUPP
// on a host filesystem that cannot.
func punchFile(file *os.File, offset, length int64) error {
	return unix.Fallocate(int(file.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, offset, length)
}

// directoryFDPath returns a path that names the open directory dir.
func directoryFDPath(dir *os.File) (string, error) {
	return fmt.Sprintf("/proc/self/fd/%d", dir.Fd()), nil
}

func hostCapacity(dir *os.File) (Capacity, error) {
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &st); err != nil {
		return Capacity{}, err
	}
	// Linux counts blocks in fragments.
	size := uint64(st.Frsize)
	if size == 0 {
		size = uint64(st.Bsize)
	}
	return Capacity{
		TotalBytes:     st.Blocks * size,
		FreeBytes:      st.Bfree * size,
		AvailableBytes: st.Bavail * size,
		TotalFiles:     st.Files,
		FreeFiles:      st.Ffree,
	}, nil
}
