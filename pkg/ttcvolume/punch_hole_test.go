// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ttcvolume

import (
	"bytes"
	"os"
	"testing"
)

// A hole that a branch punches in a file reads as zeroes there, keeps the
// file's size, and leaves the snapshot that the branch shares with another
// alone: the first punch after a fork copies the object, as a write does.
func TestPunchHoleIsBranchLocal(t *testing.T) {
	manager, err := OpenManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, err := manager.Create("punch")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	ino, err := repo.CreateRegular(MainBranch, RootInode, "file", 0644, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{0xff}, 3*4096)
	if _, _, err := repo.WriteAt(MainBranch, ino, data, 0); err != nil {
		t.Fatal(err)
	}
	if err := repo.Fork(MainBranch, "child"); err != nil {
		t.Fatal(err)
	}
	notified := false
	cloned, err := repo.PunchHoleWithCoW("child", ino, 100, 2*4096, func() { notified = true })
	if err != nil {
		t.Fatalf("PunchHoleWithCoW: %v", err)
	}
	if !cloned || !notified {
		t.Errorf("the first punch after the fork: cloned=%t, notified=%t; want both", cloned, notified)
	}
	want := bytes.Clone(data)
	clear(want[100 : 100+2*4096])
	got := make([]byte, len(data))
	if n, err := repo.ReadAt("child", ino, got, 0); err != nil || n != len(got) {
		t.Fatalf("ReadAt child: n=%d err=%v", n, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("child's file after the punch differs from the expected bytes at %d", firstDifference(got, want))
	}
	if n, err := repo.ReadAt(MainBranch, ino, got, 0); err != nil || n != len(got) {
		t.Fatalf("ReadAt main: n=%d err=%v", n, err)
	}
	if !bytes.Equal(got, data) {
		t.Errorf("the child's punch changed main's file at %d", firstDifference(got, data))
	}
	for _, branch := range []string{MainBranch, "child"} {
		inode, err := repo.Inode(branch, ino)
		if err != nil {
			t.Fatal(err)
		}
		if inode.Size != int64(len(data)) {
			t.Errorf("%s's file size is %d after the punch, want %d", branch, inode.Size, len(data))
		}
	}

	// A hole past the end of the file changes nothing.
	if _, err := repo.PunchHoleWithCoW("child", ino, int64(len(data)), 4096, nil); err != nil {
		t.Fatalf("PunchHoleWithCoW past the end: %v", err)
	}
	if inode, err := repo.Inode("child", ino); err != nil {
		t.Fatal(err)
	} else if inode.Size != int64(len(data)) {
		t.Errorf("a hole past the end resized the file to %d", inode.Size)
	}
}

// Without the host's hole punching, the range is written with zeroes, which
// stop at the file's end.
func TestZeroFileRange(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "zero")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data := bytes.Repeat([]byte{0xff}, 200<<10)
	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zeroFileRange(file, 1, 150<<10); err != nil {
		t.Fatalf("zeroFileRange: %v", err)
	}
	if err := zeroFileRange(file, 190<<10, 20<<10); err != nil {
		t.Fatalf("zeroFileRange across the end: %v", err)
	}
	want := bytes.Clone(data)
	clear(want[1 : 1+150<<10])
	clear(want[190<<10:])
	got, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("after zeroFileRange, the file (%d bytes) differs from the expected (%d bytes) at %d", len(got), len(want), firstDifference(got, want))
	}
}

// Reserving blocks with keepSize leaves the file's size alone.
func TestAllocateKeepSize(t *testing.T) {
	manager, err := OpenManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, err := manager.Create("keepsize")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	ino, err := repo.CreateRegular(MainBranch, RootInode, "file", 0644, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.WriteAt(MainBranch, ino, []byte("abc"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AllocateWithCoW(MainBranch, ino, 0, 1<<20, true /* keepSize */, nil); err != nil {
		t.Fatalf("AllocateWithCoW with keepSize: %v", err)
	}
	if inode, err := repo.Inode(MainBranch, ino); err != nil {
		t.Fatal(err)
	} else if inode.Size != 3 {
		t.Errorf("after reserving 1 MiB with keepSize, the file's size is %d, want 3", inode.Size)
	}
	if _, err := repo.AllocateWithCoW(MainBranch, ino, 0, 2, false /* keepSize */, nil); err != nil {
		t.Fatalf("AllocateWithCoW within the file: %v", err)
	}
	got := make([]byte, 3)
	if n, err := repo.ReadAt(MainBranch, ino, got, 0); err != nil || n != 3 || string(got) != "abc" {
		t.Errorf("after allocating within the file, ReadAt = (%d, %q, %v), want (3, \"abc\", nil)", n, got[:n], err)
	}
}

// firstDifference returns the first index at which a and b differ.
func firstDifference(a, b []byte) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}
