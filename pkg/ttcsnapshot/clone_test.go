// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ttcsnapshot

import (
	"bytes"
	"io"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// A clone that copies, as when the host cannot reflink, has its source's
// bytes and size, and its holes.
func TestCloneCopyKeepsHoles(t *testing.T) {
	dir := t.TempDir()
	graph, err := Open(filepath.Join(dir, "graph"))
	if err != nil {
		t.Fatal(err)
	}
	defer graph.Close()
	data, err := OpenLocalDataStore(filepath.Join(dir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	origin, err := graph.AllocateWorking()
	if err != nil {
		t.Fatal(err)
	}
	ids, err := graph.ReserveObjects(origin, []ObjectKind{ObjectKindFile, ObjectKindFile, ObjectKindFile})
	if err != nil {
		t.Fatal(err)
	}

	// A sparse source: 64 KiB of data at 0 and at 1 MiB, in 3 MiB.
	const mib = 1 << 20
	if _, err := data.InstallEmptyDeferred(ids[0]); err != nil {
		t.Fatal(err)
	}
	source, err := data.OpenFile(ids[0], unix.O_RDWR, -1)
	if err != nil {
		t.Fatal(err)
	}
	for _, off := range []int64{0, mib} {
		if _, err := source.WriteAt(bytes.Repeat([]byte{byte(1 + off/mib)}, 64<<10), off); err != nil {
			t.Fatal(err)
		}
	}
	if err := source.Truncate(3 * mib); err != nil {
		t.Fatal(err)
	}
	// APFS can allocate the zeros that a write past the end or an extending
	// truncate leaves, when it writes the file back, so the store punches the
	// holes of its sparse objects; so does the test. The holes are checked
	// written back, as the clone reads them.
	punchHole(source, 64<<10, mib-64<<10)
	punchHole(source, mib+64<<10, 2*mib-64<<10)
	if err := source.Sync(); err != nil {
		t.Fatal(err)
	}
	if hole, err := unix.Seek(int(source.Fd()), 0, unix.SEEK_HOLE); err != nil || hole != 64<<10 {
		source.Close()
		t.Skipf("the host's temporary file system has no holes (SEEK_HOLE: %d, %v)", hole, err)
	}
	want, err := io.ReadAll(io.NewSectionReader(source, 0, 3*mib))
	source.Close()
	if err != nil {
		t.Fatal(err)
	}

	// An empty source, and one with no holes.
	if _, err := data.InstallEmptyDeferred(ids[1]); err != nil {
		t.Fatal(err)
	}
	dense := bytes.Repeat([]byte("dense"), 100000)
	if err := data.InstallDeferred(ids[2], bytes.NewReader(dense), int64(len(dense))); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name     string
		from     ObjectID
		want     []byte
		maxBytes int64 // of allocated blocks
	}{
		{"sparse", ids[0], want, 2 * 64 << 10},
		{"empty", ids[1], nil, 0},
		{"dense", ids[2], dense, int64(len(dense)) + 4096},
	} {
		reserved, err := graph.ReserveObjects(origin, []ObjectKind{ObjectKindFile})
		if err != nil {
			t.Fatal(err)
		}
		to := reserved[0]
		if err := data.Clone(c.from, to, false /* tryReflink */); err != nil {
			t.Fatalf("%s: Clone: %v", c.name, err)
		}
		clone, err := data.Open(to, int64(len(c.want)))
		if err != nil {
			t.Fatalf("%s: the clone: %v", c.name, err)
		}
		got, err := io.ReadAll(clone)
		if err != nil {
			clone.Close()
			t.Fatal(err)
		}
		if !bytes.Equal(got, c.want) {
			t.Errorf("%s: the clone's bytes differ from its source's", c.name)
		}
		var st unix.Stat_t
		if err := unix.Fstat(int(clone.Fd()), &st); err != nil {
			clone.Close()
			t.Fatal(err)
		}
		if st.Blocks*512 > c.maxBytes {
			t.Errorf("%s: the clone has %d bytes of blocks, want at most %d", c.name, st.Blocks*512, c.maxBytes)
		}
		if c.name == "sparse" {
			if hole, err := unix.Seek(int(clone.Fd()), 0, unix.SEEK_HOLE); err != nil || hole != 64<<10 {
				t.Errorf("sparse: the clone's first hole is at %d, %v; want %d", hole, err, 64<<10)
			}
		}
		clone.Close()
	}
}
