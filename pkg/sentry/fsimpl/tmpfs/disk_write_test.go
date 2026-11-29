// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmpfs

import (
	"bytes"
	"io"
	"testing"

	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/errors/linuxerr"
	"gvisor.dev/gvisor/pkg/fspath"
	"gvisor.dev/gvisor/pkg/hostarch"
	"gvisor.dev/gvisor/pkg/sentry/contexttest"
	"gvisor.dev/gvisor/pkg/sentry/kernel/auth"
	"gvisor.dev/gvisor/pkg/sentry/vfs"
	"gvisor.dev/gvisor/pkg/ttcvolume"
	"gvisor.dev/gvisor/pkg/usermem"
)

// A write to a file on a volume that stops at a bad address keeps what it
// wrote, as Linux's: the file grows by it. It used to return how much it
// wrote and leave the file's size as it was, the bytes past it.
func TestDiskVolumeWriteStoppedByBadAddressGrowsFile(t *testing.T) {
	ctx := contexttest.RootContext(t)
	creds := auth.CredentialsFromContext(ctx)
	manager, err := ttcvolume.OpenManager(t.TempDir())
	if err != nil {
		t.Fatalf("OpenManager: %v", err)
	}
	repository, err := manager.Create("partial-write-test")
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
	fd, err := vfsObj.OpenAt(ctx, creds, pop, &vfs.OpenOptions{Flags: linux.O_CREAT | linux.O_RDWR, Mode: 0644})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer fd.DecRef(ctx)
	if _, err := fd.PWrite(ctx, usermem.BytesIOSequence([]byte("01234567")), 0, vfs.WriteOptions{}); err != nil {
		t.Fatalf("pwrite: %v", err)
	}

	// One good byte, then nine at addresses that fault.
	src := usermem.IOSequence{
		IO:    &usermem.BytesIO{Bytes: []byte("h")},
		Addrs: hostarch.AddrRangeSeqOf(hostarch.AddrRange{Start: 0, End: 10}),
	}
	n, err := fd.PWrite(ctx, src, 8, vfs.WriteOptions{})
	if n != 1 || !linuxerr.Equals(linuxerr.EFAULT, err) {
		t.Errorf("pwrite of a partly bad buffer = (%d, %v), want (1, EFAULT)", n, err)
	}
	stat, err := vfsObj.StatAt(ctx, creds, pop, &vfs.StatOptions{Mask: linux.STATX_SIZE})
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if stat.Size != 9 {
		t.Errorf("after the write, the file's size is %d, want 9", stat.Size)
	}
	got := make([]byte, 16)
	m, err := fd.PRead(ctx, usermem.BytesIOSequence(got), 0, vfs.ReadOptions{})
	if err != nil && err != io.EOF {
		t.Fatalf("pread: %v", err)
	}
	if !bytes.Equal(got[:m], []byte("01234567h")) {
		t.Errorf("the file holds %q, want %q", got[:m], "01234567h")
	}
}
