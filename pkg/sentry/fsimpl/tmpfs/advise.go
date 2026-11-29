// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmpfs

import (
	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/context"
)

// Advise implements vfs.FileAdviser. A file of the Sentry's memory has no
// cache to drop or fill, as Linux's tmpfs. A volume file's pages are its host
// object's, in the host's page cache, which takes posix_fadvise(2) advice:
// POSIX_FADV_DONTNEED drops the range's pages (starting the write-out of
// dirty ones first, as Linux), as Redis asks of a snapshot it wrote and fio
// before it reads, and POSIX_FADV_WILLNEED reads them ahead, as PostgreSQL
// asks of the blocks a bitmap scan will read. The other advice is about how a
// descriptor reads, which the host object's descriptor, shared by the file's
// descriptions, cannot take for one of them.
func (fd *regularFileFD) Advise(ctx context.Context, offset, length int64, advice int32) error {
	f := fd.inode().impl.(*regularFile)
	if f.inode.fs.diskVolume == nil {
		return nil
	}
	switch advice {
	case linux.POSIX_FADV_DONTNEED:
		if !f.diskDataLocal.Load() {
			// This Sentry has neither read nor written the file.
			return nil
		}
	case linux.POSIX_FADV_WILLNEED:
		// Reading the file materializes it, as a read would.
		if err := f.ensureDiskData(); err != nil {
			return err
		}
	default:
		return nil
	}
	f.diskIOMu.Lock()
	defer f.diskIOMu.Unlock()
	file, _, err := f.openDiskIOLocked(false /* writable */, nil /* onCoW */)
	if err != nil {
		return err
	}
	return adviseFile(int(file.Fd()), offset, length, advice)
}
