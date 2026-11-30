// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kernel

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// waitFor waits up to 5 s for cond, and fails the test if it never holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// A writeback publishes periodically, also past a failed publication; a hold
// waits out a publication under way and keeps others from starting; stop
// waits out one too, and a stopped writeback starts again.
func TestMetadataWriteback(t *testing.T) {
	var w kernelWriteback
	var publications, running atomic.Int32
	release := make(chan struct{})
	block := atomic.Bool{}
	publish := func() error {
		running.Add(1)
		defer running.Add(-1)
		if block.Load() {
			<-release
		}
		if publications.Add(1) == 1 {
			return errors.New("the first fails")
		}
		return nil
	}

	w.start(time.Millisecond, publish)
	waitFor(t, "two publications", func() bool { return publications.Load() >= 2 })

	// A hold waits for the publication under way.
	block.Store(true)
	waitFor(t, "a publication to block", func() bool { return running.Load() == 1 })
	held := make(chan func())
	go func() { held <- w.hold() }()
	select {
	case <-held:
		t.Fatal("hold returned while a publication ran")
	case <-time.After(20 * time.Millisecond):
	}
	block.Store(false)
	close(release)
	unhold := <-held
	before := publications.Load()
	time.Sleep(20 * time.Millisecond)
	if got := publications.Load(); got != before || running.Load() != 0 {
		t.Fatalf("%d publications while held", got-before)
	}
	unhold()
	waitFor(t, "a publication after the hold", func() bool { return publications.Load() > before })

	// Stop waits for the publication under way, and none follows.
	release = make(chan struct{})
	block.Store(true)
	waitFor(t, "a publication to block", func() bool { return running.Load() == 1 })
	stopped := make(chan struct{})
	go func() {
		w.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned while a publication ran")
	case <-time.After(20 * time.Millisecond):
	}
	block.Store(false)
	close(release)
	<-stopped
	after := publications.Load()
	time.Sleep(20 * time.Millisecond)
	if got := publications.Load(); got != after {
		t.Fatalf("%d publications after stop", got-after)
	}
	w.stop()

	w.start(time.Millisecond, publish)
	waitFor(t, "a publication after a restart", func() bool { return publications.Load() > after })
	w.stop()
}
