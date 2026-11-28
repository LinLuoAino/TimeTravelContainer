// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vfs

// relatimeMaxAge is how old an atime may grow before an access updates it
// under relatime.
const relatimeMaxAge = 24 * 60 * 60 * 1e9

// RelatimeUpdate returns whether an access at now, in nanoseconds, updates an
// atime, given the file's atime, mtime and ctime: under relatime, Linux's
// default for a mount that is neither noatime nor strictatime, only when the
// atime is not after the mtime or the ctime, or is a day old (see Linux's
// fs/inode.c:relatime_need_update). An atime that every read updates makes
// every read a metadata write, which a filesystem that persists metadata, as
// TTC's volumes do, must then write back.
func RelatimeUpdate(atime, mtime, ctime, now int64) bool {
	return mtime >= atime || ctime >= atime || now-atime >= relatimeMaxAge
}
