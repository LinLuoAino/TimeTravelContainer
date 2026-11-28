// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmpfs

import (
	"bytes"
	"io"
	"testing"

	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/fspath"
	"gvisor.dev/gvisor/pkg/sentry/contexttest"
	"gvisor.dev/gvisor/pkg/sentry/kernel/auth"
	"gvisor.dev/gvisor/pkg/sentry/vfs"
	"gvisor.dev/gvisor/pkg/ttcvolume"
	"gvisor.dev/gvisor/pkg/usermem"
)

// A read of a file on a volume ends at the file's size, not its object's. A
// sandbox that dies leaves an object longer than its file where the volume
// never recorded an unsynced write's growth, and reads returned those bytes
// past st_size.
func TestDiskVolumeReadEndsAtFileSize(t *testing.T) {
	ctx := contexttest.RootContext(t)
	creds := auth.CredentialsFromContext(ctx)
	manager, err := ttcvolume.OpenManager(t.TempDir())
	if err != nil {
		t.Fatalf("OpenManager: %v", err)
	}
	repository, err := manager.Create("read-size-test")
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
	fd, err := vfsObj.OpenAt(ctx, creds, &vfs.PathOperation{Root: root, Start: root, Path: fspath.Parse("f")}, &vfs.OpenOptions{Flags: linux.O_CREAT | linux.O_RDWR, Mode: 0644})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer fd.DecRef(ctx)
	want := bytes.Repeat([]byte{'a'}, 8192)
	if _, err := fd.PWrite(ctx, usermem.BytesIOSequence(want), 0, vfs.WriteOptions{}); err != nil {
		t.Fatalf("pwrite: %v", err)
	}

	// Grow the object behind the file, as the write whose growth a dead
	// sandbox never recorded.
	rf := fd.Impl().(*regularFileFD).inode().impl.(*regularFile)
	object, _, _, err := repository.OpenDataFile(ttcvolume.MainBranch, rf.inode.ino, true)
	if err != nil {
		t.Fatalf("OpenDataFile: %v", err)
	}
	_, err = object.WriteAt(bytes.Repeat([]byte{'z'}, 4096), int64(len(want)))
	object.Close()
	if err != nil {
		t.Fatalf("growing the object: %v", err)
	}

	got := make([]byte, 16384)
	n, err := fd.PRead(ctx, usermem.BytesIOSequence(got), 0, vfs.ReadOptions{})
	if err != nil && err != io.EOF {
		t.Fatalf("pread: %v", err)
	}
	if !bytes.Equal(got[:n], want) {
		t.Errorf("pread returned %d bytes, want the file's %d", n, len(want))
	}
	n, err = fd.PRead(ctx, usermem.BytesIOSequence(got), int64(len(want)), vfs.ReadOptions{})
	if n != 0 || (err != nil && err != io.EOF) {
		t.Errorf("pread at the file's end = (%d, %v), want (0, EOF)", n, err)
	}
}
