// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ttcvolume

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"
)

// deleteTestState returns branch metadata holding directory 2 with entries
// "a" (inode 10) and "b" (inode 11), loaded or not, and directory 3 with "c"
// (inode 12).
func deleteTestState(t *testing.T, loaded bool) *branchMetadata {
	t.Helper()
	state := newBranchMetadata(Branch{})
	for _, inode := range []Inode{
		{Number: 2, Type: "directory"}, {Number: 3, Type: "directory"},
		{Number: 10, Type: "regular"}, {Number: 11, Type: "regular"}, {Number: 12, Type: "regular"},
	} {
		if err := applyMetadataOps(state, []metadataOp{{Kind: metadataSetInode, Inode: &inode}}); err != nil {
			t.Fatal(err)
		}
	}
	if loaded {
		state.loadedDirectories[2] = true
	}
	for _, e := range []struct {
		parent uint64
		name   string
		inode  uint64
	}{{2, "a", 10}, {2, "b", 11}, {3, "c", 12}} {
		if err := applyMetadataOps(state, []metadataOp{{Kind: metadataSetEntry, Parent: e.parent, Entry: &DirectoryEntry{Name: e.name, Inode: e.inode}}}); err != nil {
			t.Fatal(err)
		}
	}
	return state
}

// Deleting an inode removes the entries in it, if it is a directory, and
// marks them deleted, whether or not the directory is loaded or its inode is
// known; deleting a file touches no entry.
func TestDeleteInodeRemovesItsEntries(t *testing.T) {
	for _, tc := range []struct {
		name          string
		loaded        bool
		forgetInode   bool
		deleted       uint64
		wantEntries   []metadataEntryKey
		wantTombstone []metadataEntryKey
	}{
		{name: "file", deleted: 10, wantEntries: []metadataEntryKey{{2, "a"}, {2, "b"}, {3, "c"}}},
		{name: "loaded directory", loaded: true, deleted: 2, wantEntries: []metadataEntryKey{{3, "c"}}, wantTombstone: []metadataEntryKey{{2, "a"}, {2, "b"}}},
		{name: "directory", deleted: 2, wantEntries: []metadataEntryKey{{3, "c"}}, wantTombstone: []metadataEntryKey{{2, "a"}, {2, "b"}}},
		{name: "unknown directory", forgetInode: true, deleted: 2, wantEntries: []metadataEntryKey{{3, "c"}}, wantTombstone: []metadataEntryKey{{2, "a"}, {2, "b"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := deleteTestState(t, tc.loaded)
			if tc.forgetInode {
				delete(state.inodes, tc.deleted)
			}
			if err := applyMetadataOps(state, []metadataOp{{Kind: metadataDeleteInode, Number: tc.deleted}}); err != nil {
				t.Fatal(err)
			}
			if len(state.entries) != len(tc.wantEntries) {
				t.Errorf("entries %v, want %v", state.entries, tc.wantEntries)
			}
			for _, key := range tc.wantEntries {
				if _, ok := state.entries[key]; !ok {
					t.Errorf("entry %v is gone", key)
				}
			}
			if len(state.deletedEntries) != len(tc.wantTombstone) {
				t.Errorf("deleted entries %v, want %v", state.deletedEntries, tc.wantTombstone)
			}
			for _, key := range tc.wantTombstone {
				if !state.deletedEntries[key] {
					t.Errorf("entry %v is not marked deleted", key)
				}
			}
			if !state.deletedInodes[tc.deleted] || state.loadedDirectories[tc.deleted] || state.directories[tc.deleted] != nil {
				t.Errorf("inode %d not deleted: deleted %t, loaded %t, directory %v", tc.deleted, state.deletedInodes[tc.deleted], state.loadedDirectories[tc.deleted], state.directories[tc.deleted])
			}
		})
	}
}

// BenchmarkDeleteFileInodes deletes files from a branch holding many entries:
// each deletion scanned every entry before, so removing a tree was quadratic.
func BenchmarkDeleteFileInodes(b *testing.B) {
	const files = 20000
	state := newBranchMetadata(Branch{})
	state.loadedDirectories[RootInode] = true
	var ops []metadataOp
	for i := 0; i < files; i++ {
		inode := Inode{Number: uint64(100 + i), Type: "regular", Nlink: 1}
		ops = append(ops, metadataOp{Kind: metadataSetInode, Inode: &inode},
			metadataOp{Kind: metadataSetEntry, Parent: RootInode, Entry: &DirectoryEntry{Name: fmt.Sprintf("f%d", i), Inode: inode.Number}})
	}
	if err := applyMetadataOps(state, ops); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ino := uint64(100 + i%files)
		if err := applyMetadataOps(state, []metadataOp{{Kind: metadataDeleteInode, Number: ino}}); err != nil {
			b.Fatal(err)
		}
		inode := Inode{Number: ino, Type: "regular"}
		if err := applyMetadataOps(state, []metadataOp{{Kind: metadataSetInode, Inode: &inode}}); err != nil {
			b.Fatal(err)
		}
	}
}

// Publishing a batch spends the negative entries of what it deleted: the new
// root no longer holds those names and inodes. They were kept, and a branch
// that made and removed files grew by every name it ever removed.
func TestPublishedDeletionsLeaveNoNegativeEntries(t *testing.T) {
	manager := openTestManager(t)
	repository, err := manager.Create("churn")
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	kept, err := repository.CreateRegular(MainBranch, RootInode, "kept", 0644, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	const files = 1000
	for round := 0; round < 3; round++ {
		for i := 0; i < files; i++ {
			if _, err := repository.CreateRegular(MainBranch, RootInode, fmt.Sprintf("f-%d-%04d", round, i), 0644, 0, 0); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < files; i++ {
			if err := repository.Unlink(MainBranch, RootInode, fmt.Sprintf("f-%d-%04d", round, i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := repository.SyncMetadata(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"f-0-0000", "f-1-0500", "f-2-0999"} {
		if _, err := repository.Lookup(MainBranch, RootInode, name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Lookup(%q) after its removal: %v, want ErrNotExist", name, err)
		}
	}
	if ino, err := repository.Lookup(MainBranch, RootInode, "kept"); err != nil || ino != kept {
		t.Errorf("Lookup(kept) = (%d, %v), want (%d, nil)", ino, err, kept)
	}
	branch, err := repository.Branch(MainBranch)
	if err != nil {
		t.Fatal(err)
	}
	state, err := repository.metadataForBranch(branch)
	if err != nil {
		t.Fatal(err)
	}
	state.mu.RLock()
	inodes, entries := len(state.deletedInodes), len(state.deletedEntries)
	state.mu.RUnlock()
	if inodes != 0 || entries != 0 {
		t.Errorf("after publishing %d removals, the branch keeps %d negative inodes and %d negative entries, want none", 3*files, inodes, entries)
	}
}
