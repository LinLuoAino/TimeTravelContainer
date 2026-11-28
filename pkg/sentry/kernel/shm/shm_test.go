// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package shm

import (
	"bytes"
	"testing"

	"gvisor.dev/gvisor/pkg/hostarch"
	"gvisor.dev/gvisor/pkg/safemem"
	"gvisor.dev/gvisor/pkg/sentry/contexttest"
	"gvisor.dev/gvisor/pkg/sentry/memmap"
	"gvisor.dev/gvisor/pkg/sentry/pgalloc"
	"gvisor.dev/gvisor/pkg/sentry/usage"
)

// A live fork's segment copies its shared pages on first use. Its data and CoW
// sets map the same pages but need not split them alike; a copy across two
// data segments under one CoW segment failed ("CoW range has no data
// segment"), and the last copy of a segment dereferenced a nil set node.
func TestCopyOnWriteAcrossDataSegments(t *testing.T) {
	ctx := contexttest.Context(t)
	mf := pgalloc.MemoryFileFromContext(ctx)
	fr, err := mf.Allocate(2*hostarch.PageSize, pgalloc.AllocOpts{
		Kind: usage.Anonymous,
		Mode: pgalloc.AllocateAndWritePopulate,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := append(bytes.Repeat([]byte{'a'}, hostarch.PageSize), bytes.Repeat([]byte{'b'}, hostarch.PageSize)...)
	ims, err := mf.MapInternal(fr, hostarch.Write)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := safemem.CopySeq(ims, safemem.BlockSeqOf(safemem.BlockFromSafeSlice(want))); err != nil || n != uint64(len(want)) {
		t.Fatalf("initializing the segment: n=%d err=%v", n, err)
	}

	s := &Shm{mf: mf}
	both := memmap.MappableRange{Start: 0, End: 2 * hostarch.PageSize}
	s.data.InsertWithoutMerging(s.data.FindGap(0), memmap.MappableRange{Start: 0, End: hostarch.PageSize}, fr.Start)
	s.data.InsertWithoutMerging(s.data.FindGap(hostarch.PageSize), memmap.MappableRange{Start: hostarch.PageSize, End: 2 * hostarch.PageSize}, fr.Start+hostarch.PageSize)
	s.cow.Insert(s.cow.FindGap(0), both, fr.Start)

	// pages returns the MemoryFile offset of each of the segment's pages.
	pages := func() [2]uint64 {
		var offsets [2]uint64
		for i := range offsets {
			mr := memmap.MappableRange{Start: uint64(i) * hostarch.PageSize, End: uint64(i+1) * hostarch.PageSize}
			offsets[i] = s.data.FindSegment(mr.Start).FileRangeOf(mr).Start
		}
		return offsets
	}
	s.dataMu.Lock()
	shared := pages()
	err = s.copyOnWriteLocked(ctx, both)
	empty := s.cow.IsEmpty()
	copied := pages()
	s.dataMu.Unlock()
	if err != nil {
		t.Fatalf("copyOnWriteLocked across two data segments: %v", err)
	}
	defer func() {
		for _, off := range copied {
			mf.DecRef(memmap.FileRange{Start: off, End: off + hostarch.PageSize})
		}
	}()
	if !empty {
		t.Error("copyOnWriteLocked left CoW ranges")
	}
	var got []byte
	for i, off := range copied {
		if off == shared[i] {
			t.Errorf("page %d still maps the page it shared, %#x", i, off)
		}
		ims, err := mf.MapInternal(memmap.FileRange{Start: off, End: off + hostarch.PageSize}, hostarch.Read)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, hostarch.PageSize)
		if _, err := safemem.CopySeq(safemem.BlockSeqOf(safemem.BlockFromSafeSlice(b)), ims); err != nil {
			t.Fatal(err)
		}
		got = append(got, b...)
	}
	if !bytes.Equal(got, want) {
		t.Error("the copy changed the segment's contents")
	}
}
