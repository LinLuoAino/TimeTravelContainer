// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmpfs

import (
	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/context"
)

// SyncFileRange implements vfs.FileRangeSyncer. A file of the Sentry's
// memory has no pages to write out, as Linux's tmpfs. A volume file's pages
// are its host object's, which sync_file_range(2) is passed to:
// SYNC_FILE_RANGE_WRITE starts their write-out early, as dpkg, PostgreSQL and
// Redis ask before they sync, and SYNC_FILE_RANGE_WAIT_AFTER waits for the
// range's pages only, not for the file's metadata and the volume's journal,
// as fsync(2) does.
func (fd *regularFileFD) SyncFileRange(ctx context.Context, offset, nbytes int64, flags uint32) error {
	f := fd.inode().impl.(*regularFile)
	if f.inode.fs.diskVolume == nil || !f.diskDataLocal.Load() {
		// No write through this Sentry has dirtied the object's pages
		// (ensureDiskData precedes every write).
		return nil
	}
	// The cached descriptor may be closed for the descriptor budget once
	// diskIOMu is unlocked, and a wait must not hold the file's reads and
	// writes: use a duplicate.
	f.diskIOMu.Lock()
	file, _, err := f.openDiskIOLocked(false /* writable */, nil /* onCoW */)
	hostFD := -1
	if err == nil {
		hostFD, err = unix.Dup(int(file.Fd()))
	}
	f.diskIOMu.Unlock()
	if err != nil {
		return diskVolumeError("open regular-file data for sync_file_range", err)
	}
	defer unix.Close(hostFD)
	if err := syncFileRange(hostFD, offset, nbytes, flags); err != nil {
		reportDiskVolumeFailure("sync regular-file range", err)
		return diskVolumeError("sync regular-file range", err)
	}
	return nil
}
