// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmpfs

import (
	"bytes"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/fspath"
	"gvisor.dev/gvisor/pkg/sentry/contexttest"
	"gvisor.dev/gvisor/pkg/sentry/kernel/auth"
	"gvisor.dev/gvisor/pkg/sentry/vfs"
	"gvisor.dev/gvisor/pkg/ttcvolume"
	"gvisor.dev/gvisor/pkg/usermem"
)

// residentPages returns how many of the host object's pages of rf the host's
// page cache holds.
func residentPages(t *testing.T, rf *regularFile, size int) int {
	t.Helper()
	rf.diskIOMu.Lock()
	file, _, err := rf.openDiskIOLocked(false, nil)
	if err != nil {
		rf.diskIOMu.Unlock()
		t.Fatalf("openDiskIOLocked: %v", err)
	}
	m, err := unix.Mmap(int(file.Fd()), 0, size, unix.PROT_READ, unix.MAP_SHARED)
	rf.diskIOMu.Unlock()
	if err != nil {
		t.Fatalf("mmap: %v", err)
	}
	defer unix.Munmap(m)
	vec := make([]byte, (size+4095)/4096)
	if _, _, errno := unix.Syscall(unix.SYS_MINCORE, uintptr(unsafe.Pointer(&m[0])), uintptr(len(m)), uintptr(unsafe.Pointer(&vec[0]))); errno != 0 {
		t.Fatalf("mincore: %v", errno)
	}
	n := 0
	for _, v := range vec {
		n += int(v & 1)
	}
	return n
}

// posix_fadvise(2) of a volume file drops its host object's pages from the
// host's page cache (POSIX_FADV_DONTNEED) and reads them ahead
// (POSIX_FADV_WILLNEED); the file reads the same after both. A file of the
// Sentry's memory takes the advice and keeps its contents.
func TestAdvise(t *testing.T) {
	ctx := contexttest.RootContext(t)
	creds := auth.CredentialsFromContext(ctx)
	manager, err := ttcvolume.OpenManager(t.TempDir())
	if err != nil {
		t.Fatalf("OpenManager: %v", err)
	}
	repository, err := manager.Create("advise-test")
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
	rf := fd.Impl().(*regularFileFD).inode().impl.(*regularFile)

	const size = 1 << 20
	data := bytes.Repeat([]byte("advice"), size/6+1)[:size]
	if n, err := fd.PWrite(ctx, usermem.BytesIOSequence(data), 0, vfs.WriteOptions{}); err != nil || n != size {
		t.Fatalf("PWrite: n=%d err=%v", n, err)
	}
	// Only clean pages leave at once.
	if err := fd.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if err := fd.Advise(ctx, 0, 0, linux.POSIX_FADV_DONTNEED); err != nil {
		t.Fatalf("Advise(POSIX_FADV_DONTNEED): %v", err)
	}
	if n := residentPages(t, rf, size); n > size/4096/8 {
		t.Errorf("after POSIX_FADV_DONTNEED the host still caches %d of the file's %d pages", n, size/4096)
	}
	if err := fd.Advise(ctx, 0, size, linux.POSIX_FADV_WILLNEED); err != nil {
		t.Fatalf("Advise(POSIX_FADV_WILLNEED): %v", err)
	}
	// The host reads ahead asynchronously, and as much as its readahead
	// bounds allow.
	resident := 0
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if resident = residentPages(t, rf, size); resident != 0 {
			break
		}
	}
	if resident == 0 {
		t.Error("POSIX_FADV_WILLNEED read none of the file's pages ahead")
	}
	if got := fileBytes(ctx, t, fd, size); !bytes.Equal(got, data) {
		t.Errorf("after the advice, the file differs at %d", firstDiff(got, data))
	}
	for _, advice := range []int32{linux.POSIX_FADV_NORMAL, linux.POSIX_FADV_RANDOM, linux.POSIX_FADV_SEQUENTIAL, linux.POSIX_FADV_NOREUSE} {
		if err := fd.Advise(ctx, 0, 0, advice); err != nil {
			t.Errorf("Advise(%d): %v", advice, err)
		}
	}

	memoryFD, cleanup, err := newFileFD(ctx, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	defer memoryFD.DecRef(ctx)
	if n, err := memoryFD.PWrite(ctx, usermem.BytesIOSequence(data), 0, vfs.WriteOptions{}); err != nil || n != size {
		t.Fatalf("PWrite: n=%d err=%v", n, err)
	}
	for _, advice := range []int32{linux.POSIX_FADV_DONTNEED, linux.POSIX_FADV_WILLNEED} {
		if err := memoryFD.Advise(ctx, 0, 0, advice); err != nil {
			t.Errorf("memory file: Advise(%d): %v", advice, err)
		}
	}
	if got := fileBytes(ctx, t, memoryFD, size); !bytes.Equal(got, data) {
		t.Errorf("POSIX_FADV_DONTNEED changed a file in memory at %d", firstDiff(got, data))
	}
}
