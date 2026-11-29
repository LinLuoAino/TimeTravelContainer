// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kernel

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func metadataOf(size int, fill byte) DurableDehydrationMetadata {
	return DurableDehydrationMetadata{
		Version: durableDehydrationVersion, KernelMetadata: bytes.Repeat([]byte{fill}, size),
		Memories: []DurableDehydrationMemory{{StreamBytes: 4096}},
	}
}

func readMetadata(t *testing.T, file *os.File) []byte {
	t.Helper()
	got, err := ReadDurableDehydrationMetadata(file)
	if err != nil {
		t.Fatalf("reading the record: %v", err)
	}
	return got.KernelMetadata
}

// A rewrite of a dehydration's metadata record that runs out of space leaves
// the record it was to replace, as one that fits replaces it, longer or
// shorter. The file size limit stands in for a full disk.
func TestDehydrationMetadataRewriteOutOfSpaceKeepsTheRecord(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "metadata.state"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	small := metadataOf(1000, 'a')
	if err := writeDehydrationMetadata(file, small); err != nil {
		t.Fatal(err)
	}

	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	lowered := limit
	lowered.Cur = 64 << 10
	if lowered.Cur > limit.Max {
		t.Skipf("the file size limit is already %d", limit.Max)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &lowered); err != nil {
		t.Fatal(err)
	}
	writeErr := writeDehydrationMetadata(file, metadataOf(1<<20, 'b'))
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if writeErr == nil {
		t.Fatal("a rewrite past the file size limit succeeded")
	}
	if got := readMetadata(t, file); !bytes.Equal(got, small.KernelMetadata) {
		t.Fatalf("after a rewrite that ran out of space, the record holds %d bytes, want the %d it had", len(got), len(small.KernelMetadata))
	}

	for _, rewrite := range []DurableDehydrationMetadata{metadataOf(200000, 'c'), metadataOf(10, 'd')} {
		if err := writeDehydrationMetadata(file, rewrite); err != nil {
			t.Fatal(err)
		}
		if got := readMetadata(t, file); !bytes.Equal(got, rewrite.KernelMetadata) {
			t.Fatalf("the record holds %d bytes, want the %d rewritten", len(got), len(rewrite.KernelMetadata))
		}
	}
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(48 + len(`{"version":`)); info.Size() < want || info.Size() > 400 {
		t.Fatalf("after a shorter rewrite the file is %d bytes, want the record alone", info.Size())
	}
}
