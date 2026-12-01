// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"slices"
	"testing"
	"time"
)

// taken reports whether done is closed within a short while: whether what
// signals it took its lock.
func taken(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	case <-time.After(100 * time.Millisecond):
		return false
	}
}

// lockAsync takes l as lock does, in a goroutine, and returns what is closed
// once it took it.
func lockAsync(l *familyLock, branches []string, gone <-chan struct{}) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		if l.lock(branches, gone) {
			close(done)
		}
	}()
	return done
}

// TestFamilyLockBranches checks that commands on different branches of a
// family hold its lock at once, and commands on one branch one at a time.
func TestFamilyLockBranches(t *testing.T) {
	l := newFamilyLock()
	if !l.lock([]string{"a"}, nil) {
		t.Fatal("lock of a failed")
	}
	if !taken(lockAsync(l, []string{"b", "c"}, nil)) {
		t.Fatal("b and c waited for a")
	}
	second := lockAsync(l, []string{"c"}, nil)
	if taken(second) {
		t.Fatal("c was taken twice")
	}
	l.unlock([]string{"b", "c"})
	if !taken(second) {
		t.Fatal("c was not taken once released")
	}
}

// TestFamilyLockAlone checks that a command on the whole family waits for the
// commands on its branches, and that commands on its branches that come
// after it wait for it.
func TestFamilyLockAlone(t *testing.T) {
	l := newFamilyLock()
	l.lock([]string{"a"}, nil)
	alone := lockAsync(l, nil, nil)
	if taken(alone) {
		t.Fatal("the family was taken alone while a was held")
	}
	later := lockAsync(l, []string{"b"}, nil)
	if taken(later) {
		t.Fatal("b was taken before the family's waiting command")
	}
	l.unlock([]string{"a"})
	if !taken(alone) {
		t.Fatal("the family was not taken alone once a was released")
	}
	if taken(later) {
		t.Fatal("b was taken while the family was held alone")
	}
	l.unlock(nil)
	if !taken(later) {
		t.Fatal("b was not taken once the family was released")
	}
}

// TestFamilyLockGiveUp checks that a taker that gives up takes nothing, and
// that those waiting behind it go on.
func TestFamilyLockGiveUp(t *testing.T) {
	l := newFamilyLock()
	l.lock([]string{"a"}, nil)
	gone := make(chan struct{})
	alone := lockAsync(l, nil, gone)
	if taken(alone) {
		t.Fatal("the family was taken alone while a was held")
	}
	behind := lockAsync(l, []string{"b"}, nil)
	if taken(behind) {
		t.Fatal("b was taken before the family's waiting command")
	}
	close(gone)
	if !taken(behind) {
		t.Fatal("b still waits for a command that gave up")
	}
	if taken(alone) {
		t.Fatal("a command that gave up took the family")
	}
	if l.tryLock() {
		t.Fatal("tryLock took a family whose branches are held")
	}
	l.unlock([]string{"a"})
	l.unlock([]string{"b"})
	if !l.tryLock() {
		t.Fatal("tryLock failed on a free family")
	}
	if taken(lockAsync(l, []string{"c"}, nil)) {
		t.Fatal("c was taken while tryLock held the family")
	}
}

// TestRequestBranches checks which branches' locks commands take with their
// family's, shared, and which commands take their family's lock alone.
func TestRequestBranches(t *testing.T) {
	s := &daemonServer{}
	for _, test := range []struct {
		args []string
		want []string
	}{
		{[]string{"pause", "sc@g1"}, []string{"g1"}},
		{[]string{"container", "resume", "sc@g2"}, []string{"g2"}},
		{[]string{"kill", "-s", "TERM", "sc@g1", "sc@g3"}, []string{"g1", "g3"}},
		{[]string{"cp", "/etc/hostname", "sc@g1:/tmp/h"}, []string{"g1"}},
		{[]string{"cp", "sc@g1:/tmp/h", "/tmp/x"}, []string{"g1"}},
		{[]string{"fork", "sc@main", "x", "y"}, []string{"main", "x", "y"}},
		{[]string{"fork", "--paused", "sc@g1", "x"}, []string{"g1", "x"}},
		// A fork placed on another node, or of generated names, is the
		// family's alone.
		{[]string{"fork", "--node", "n1", "sc@main", "x"}, nil},
		{[]string{"fork", "sc@main"}, nil},
		// Commands that change what branches share.
		{[]string{"rm", "-f", "sc@g1"}, nil},
		{[]string{"dehydrate", "sc@g1"}, nil},
		{[]string{"pause", "sc"}, nil},
	} {
		got := s.requestBranches(nil, test.args, []string{"id"}, true)["id"]
		if !slices.Equal(got, test.want) {
			t.Errorf("requestBranches(%q) = %q, want %q", test.args, got, test.want)
		}
	}
	if got := s.requestBranches(nil, []string{"pause", "a@x", "b@y"}, []string{"a", "b"}, true); got != nil {
		t.Errorf("a command on two families takes branch locks %v", got)
	}
	if got := s.requestBranches(nil, []string{"pause", "sc@g1"}, []string{"id"}, false); got != nil {
		t.Errorf("a command that takes the lifecycle lock alone takes branch locks %v", got)
	}
}
