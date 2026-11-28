// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tmpfs

import (
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/abi/linux"
	"gvisor.dev/gvisor/pkg/sentry/contexttest"
	"gvisor.dev/gvisor/pkg/sentry/vfs"
	"gvisor.dev/gvisor/pkg/usermem"
)

// Reads update atime as Linux's relatime does: the first read after a write
// does, a read after that does not; every read did, and on a TTC volume
// every read thus wrote metadata back when its file was closed.
func TestReadUpdatesAtimeAsRelatime(t *testing.T) {
	ctx := contexttest.Context(t)
	fd, cleanup, err := newFileFD(ctx, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	atime := func() int64 {
		t.Helper()
		stat, err := fd.Stat(ctx, vfs.StatOptions{Mask: linux.STATX_ATIME | linux.STATX_MTIME})
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		return stat.Atime.ToNsec()
	}
	write := func() {
		t.Helper()
		time.Sleep(2 * time.Millisecond)
		if _, err := fd.PWrite(ctx, usermem.BytesIOSequence([]byte("data")), 0, vfs.WriteOptions{}); err != nil {
			t.Fatalf("PWrite: %v", err)
		}
	}
	read := func() {
		t.Helper()
		time.Sleep(2 * time.Millisecond)
		if _, err := fd.PRead(ctx, usermem.BytesIOSequence(make([]byte, 4)), 0, vfs.ReadOptions{}); err != nil {
			t.Fatalf("PRead: %v", err)
		}
	}
	write()
	before := atime()
	read()
	first := atime()
	if first <= before {
		t.Errorf("the first read after a write left atime at %d, want it after %d", first, before)
	}
	read()
	if second := atime(); second != first {
		t.Errorf("a second read moved atime from %d to %d", first, second)
	}
	write()
	read()
	if third := atime(); third <= first {
		t.Errorf("a read after another write left atime at %d, want it after %d", third, first)
	}
}

// RelatimeUpdate follows Linux's relatime_need_update.
func TestRelatimeUpdate(t *testing.T) {
	const day = int64(24 * time.Hour)
	for _, tc := range []struct {
		name                     string
		atime, mtime, ctime, now int64
		want                     bool
	}{
		{"mtime after atime", 10, 20, 5, 30, true},
		{"mtime equals atime", 10, 10, 5, 30, true},
		{"ctime after atime", 10, 5, 20, 30, true},
		{"atime after both", 20, 10, 15, 30, false},
		{"atime a day old", 20, 10, 15, 20 + day, true},
		{"atime almost a day old", 20, 10, 15, 19 + day, false},
	} {
		if got := vfs.RelatimeUpdate(tc.atime, tc.mtime, tc.ctime, tc.now); got != tc.want {
			t.Errorf("%s: RelatimeUpdate(%d, %d, %d, %d) = %t, want %t", tc.name, tc.atime, tc.mtime, tc.ctime, tc.now, got, tc.want)
		}
	}
}
