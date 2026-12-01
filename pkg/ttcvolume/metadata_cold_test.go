// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ttcvolume

import (
	"flag"
	"fmt"
	"testing"
)

// coldDirectories, if set, is how many directories BenchmarkColdDirectoryWalk
// walks instead of 1,000.
var coldDirectories = flag.Int("cold-directories", 0, "directories of BenchmarkColdDirectoryWalk")

// coldTree returns a new repository whose main branch holds directories
// directories of files files each beneath its root, published, and the
// directories' inode numbers.
func coldTree(b *testing.B, directories, files int) (*Repository, []uint64) {
	b.Helper()
	manager, err := OpenManager(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	repository, err := manager.Create("cold")
	if err != nil {
		b.Fatal(err)
	}
	dirs := make([]uint64, directories)
	for d := range dirs {
		ino, err := repository.CreateDirectory(MainBranch, RootInode, fmt.Sprintf("d%04d", d), 0755, 0, 0)
		if err != nil {
			b.Fatal(err)
		}
		dirs[d] = ino
		for f := 0; f < files; f++ {
			if _, err := repository.CreateRegular(MainBranch, ino, fmt.Sprintf("f%02d", f), 0644, 0, 0); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := repository.PublishMetadata(); err != nil {
		b.Fatal(err)
	}
	return repository, dirs
}

// BenchmarkColdDirectoryWalk walks a branch whose metadata the repository
// handle has not read yet, as a fork's or a rehydrated branch's first walk of
// its tree does: 1,000 directories of 10 files, each directory listed with
// its inodes (ListDirectoryItems, as getdents64 does), or each file looked up
// and read (Lookup and Inode, as a path walk does). It reports the cost per
// file.
func BenchmarkColdDirectoryWalk(b *testing.B) {
	directories, files := 1000, 10
	if *coldDirectories != 0 {
		directories = *coldDirectories
	}
	repository, dirs := coldTree(b, directories, files)
	defer repository.Close()
	forks := 0
	for _, phase := range []string{"list", "lookup"} {
		b.Run(phase, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				forks++
				branch := fmt.Sprintf("cold-%d", forks)
				if err := repository.Fork(MainBranch, branch); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				for _, dir := range dirs {
					if phase == "list" {
						items, err := repository.ListDirectoryItems(branch, dir)
						if err != nil || len(items) != files {
							b.Fatalf("ListDirectoryItems(%d) = %d items, %v", dir, len(items), err)
						}
						continue
					}
					for f := 0; f < files; f++ {
						ino, err := repository.Lookup(branch, dir, fmt.Sprintf("f%02d", f))
						if err != nil {
							b.Fatal(err)
						}
						if _, err := repository.Inode(branch, ino); err != nil {
							b.Fatal(err)
						}
					}
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*directories*files), "ns/file")
		})
	}
}

// The first listing of a directory overlays what the branch's unpublished
// batch changed in it on the graph's view: a name it made appears, a name it
// removed does not come back, and the branch it forked from is unchanged.
func TestColdDirectoryListingOverlaysPendingBatch(t *testing.T) {
	manager := openTestManager(t)
	repository, err := manager.Create("cold-overlay")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	dir, err := repository.CreateDirectory(MainBranch, RootInode, "dir", 0755, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := repository.CreateDirectory(MainBranch, RootInode, "other", 0755, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if _, err := repository.CreateRegular(MainBranch, dir, name, 0644, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := repository.PublishMetadata(); err != nil {
		t.Fatal(err)
	}
	if err := repository.Fork(MainBranch, "child"); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.CreateRegular("child", dir, "d", 0644, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := repository.Unlink("child", dir, "a"); err != nil {
		t.Fatal(err)
	}
	// A change in another directory is not this one's.
	if _, err := repository.CreateRegular("child", other, "e", 0644, 0, 0); err != nil {
		t.Fatal(err)
	}
	repository.metadataMu.Lock()
	state := repository.metadata["child"]
	repository.metadataMu.Unlock()
	if state == nil {
		t.Fatal("the child has no metadata")
	}
	state.mu.RLock()
	loaded := state.loadedDirectories[dir]
	state.mu.RUnlock()
	if loaded {
		t.Fatal("the directory was listed before the test lists it")
	}
	names := func(branch string) []string {
		entries, err := repository.ListDirectory(branch, dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name)
		}
		return names
	}
	if got, want := fmt.Sprint(names("child")), "[b c d]"; got != want {
		t.Errorf("the child lists %s, want %s", got, want)
	}
	if got, want := fmt.Sprint(names(MainBranch)), "[a b c]"; got != want {
		t.Errorf("main lists %s, want %s", got, want)
	}
	if err := repository.PublishMetadata(); err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(names("child")), "[b c d]"; got != want {
		t.Errorf("once published, the child lists %s, want %s", got, want)
	}
}
