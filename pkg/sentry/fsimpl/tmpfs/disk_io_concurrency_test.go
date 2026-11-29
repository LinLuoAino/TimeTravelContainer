// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmpfs

import (
	"bytes"
	"io"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/fspath"
	"gvisor.dev/gvisor/pkg/sentry/contexttest"
	"gvisor.dev/gvisor/pkg/sentry/kernel/auth"
	"gvisor.dev/gvisor/pkg/sentry/vfs"
	"gvisor.dev/gvisor/pkg/ttcvolume"
	"gvisor.dev/gvisor/pkg/usermem"
)

// Reads of a volume file run alongside each other and alongside its writes,
// while its I/O descriptor is closed under them, as a live fork or an object
// copy closes it: none fails, and the file ends up as written. (The
// descriptor budget closes it only if TryLock takes diskIOMu, which no read
// or write then holds.)
func TestDiskIOConcurrentReadersAndWriter(t *testing.T) {
	ctx := contexttest.RootContext(t)
	creds := auth.CredentialsFromContext(ctx)
	manager, err := ttcvolume.OpenManager(t.TempDir())
	if err != nil {
		t.Fatalf("OpenManager: %v", err)
	}
	repository, err := manager.Create("disk-io-concurrency")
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

	const pages = 64
	const pageSize = 4096
	want := make([]byte, pages*pageSize)
	for i := range want {
		want[i] = byte(i / pageSize)
	}
	if n, err := fd.PWrite(ctx, usermem.BytesIOSequence(want), 0, vfs.WriteOptions{}); err != nil || n != int64(len(want)) {
		t.Fatalf("PWrite: n=%d err=%v", n, err)
	}

	var (
		wg      sync.WaitGroup
		stop    atomic.Bool
		reads   atomic.Int64
		failure atomic.Value
	)
	fail := func(format string, err error) {
		failure.CompareAndSwap(nil, format+": "+err.Error())
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			buf := make([]byte, pageSize)
			for !stop.Load() {
				page := rng.Intn(pages)
				n, err := fd.PRead(ctx, usermem.BytesIOSequence(buf), int64(page*pageSize), vfs.ReadOptions{})
				if err != nil && err != io.EOF {
					fail("PRead", err)
					return
				}
				if n != pageSize {
					fail("PRead", io.ErrShortBuffer)
					return
				}
				reads.Add(1)
			}
		}(int64(r))
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		rng := rand.New(rand.NewSource(99))
		for i := 0; !stop.Load(); i++ {
			page := rng.Intn(pages)
			b := bytes.Repeat([]byte{byte(i)}, pageSize)
			if _, err := fd.PWrite(ctx, usermem.BytesIOSequence(b), int64(page*pageSize), vfs.WriteOptions{}); err != nil {
				fail("PWrite", err)
				return
			}
			copy(want[page*pageSize:], b)
		}
	}()
	go func() {
		defer wg.Done()
		for !stop.Load() {
			rf.invalidateDiskIO()
			time.Sleep(time.Millisecond)
		}
	}()
	time.Sleep(time.Second)
	stop.Store(true)
	wg.Wait()
	if f := failure.Load(); f != nil {
		t.Fatal(f)
	}
	if reads.Load() == 0 {
		t.Fatal("no read completed")
	}
	if got := fileBytes(ctx, t, fd, len(want)); !bytes.Equal(got, want) {
		t.Errorf("after the concurrent I/O, the file differs from what was written at %d", firstDiff(got, want))
	}
}
