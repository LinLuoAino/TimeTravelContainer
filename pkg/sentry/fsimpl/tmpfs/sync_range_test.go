// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmpfs

import (
	"bytes"
	"testing"

	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/fspath"
	"gvisor.dev/gvisor/pkg/sentry/contexttest"
	"gvisor.dev/gvisor/pkg/sentry/kernel/auth"
	"gvisor.dev/gvisor/pkg/sentry/vfs"
	"gvisor.dev/gvisor/pkg/ttcvolume"
	"gvisor.dev/gvisor/pkg/usermem"
)

var syncFileRangeFlags = []uint32{
	0,
	linux.SYNC_FILE_RANGE_WRITE,
	linux.SYNC_FILE_RANGE_WAIT_BEFORE,
	linux.SYNC_FILE_RANGE_WAIT_BEFORE | linux.SYNC_FILE_RANGE_WRITE,
	linux.SYNC_FILE_RANGE_WAIT_AFTER,
	linux.SYNC_FILE_RANGE_WAIT_BEFORE | linux.SYNC_FILE_RANGE_WRITE | linux.SYNC_FILE_RANGE_WAIT_AFTER,
}

// sync_file_range(2) of a volume file reaches its host object, whatever the
// flags, and of a file in memory does nothing; neither changes the file.
func TestSyncFileRange(t *testing.T) {
	ctx := contexttest.RootContext(t)
	creds := auth.CredentialsFromContext(ctx)
	manager, err := ttcvolume.OpenManager(t.TempDir())
	if err != nil {
		t.Fatalf("OpenManager: %v", err)
	}
	repository, err := manager.Create("sync-range-test")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer repository.Close()
	vfsObj := &vfs.VirtualFilesystem{}
	if err := vfsObj.Init(ctx); err != nil {
		t.Fatalf("VFS init: %v", err)
	}
	vfsObj.MustRegisterFilesystemType("tmpfs", FilesystemType{}, &vfs.RegisterFilesystemTypeOptions{AllowUserMount: true})
	opts := vfs.GetFilesystemOptions{InternalData: FilesystemOpts{DiskVolume: &DiskVolumeOptions{Repository: repository, Branch: ttcvolume.MainBranch}}}
	mntns, err := vfsObj.NewMountNamespace(ctx, creds, "", "tmpfs", &vfs.MountOptions{GetFilesystemOptions: opts}, nil)
	if err != nil {
		t.Fatalf("NewMountNamespace: %v", err)
	}
	defer mntns.DecRef(ctx)
	ctx = vfs.WithMountNamespace(ctx, mntns)
	root := mntns.Root(ctx)
	defer root.DecRef(ctx)
	pop := &vfs.PathOperation{Root: root, Start: root, Path: fspath.Parse("f")}
	volumeFD, err := vfsObj.OpenAt(ctx, creds, pop, &vfs.OpenOptions{Flags: linux.O_CREAT | linux.O_RDWR, Mode: 0644})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer volumeFD.DecRef(ctx)

	memoryFD, cleanup, err := newFileFD(ctx, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	defer memoryFD.DecRef(ctx)

	data := bytes.Repeat([]byte("sync_file_range "), 4096)
	for name, fd := range map[string]*vfs.FileDescription{"volume": volumeFD, "memory": memoryFD} {
		// Before any write, there is nothing to write out.
		if err := fd.SyncFileRange(ctx, 0, 0, linux.SYNC_FILE_RANGE_WAIT_BEFORE|linux.SYNC_FILE_RANGE_WRITE|linux.SYNC_FILE_RANGE_WAIT_AFTER); err != nil {
			t.Errorf("%s: SyncFileRange of an unwritten file: %v", name, err)
		}
		if n, err := fd.PWrite(ctx, usermem.BytesIOSequence(data), 0, vfs.WriteOptions{}); err != nil || n != int64(len(data)) {
			t.Fatalf("%s: PWrite: n=%d err=%v", name, n, err)
		}
		for _, flags := range syncFileRangeFlags {
			if err := fd.SyncFileRange(ctx, 4096, 8192, flags); err != nil {
				t.Errorf("%s: SyncFileRange(4096, 8192, %#x): %v", name, flags, err)
			}
			if err := fd.SyncFileRange(ctx, 0, 0, flags); err != nil {
				t.Errorf("%s: SyncFileRange(0, 0, %#x): %v", name, flags, err)
			}
		}
		if got := fileBytes(ctx, t, fd, len(data)); !bytes.Equal(got, data) {
			t.Errorf("%s: SyncFileRange changed the file at %d", name, firstDiff(got, data))
		}
	}
}
