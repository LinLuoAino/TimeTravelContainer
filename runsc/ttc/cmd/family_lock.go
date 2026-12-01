// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"sync"
)

// familyLock is a family's lock. A command that changes only the branches it
// names, and nothing that its family's branches share, takes the lock shared,
// with the locks of those branches; a command that changes the family as a
// whole takes it alone. Commands on different branches of one family so run
// at once, as commands on different families do: with the family's lock taken
// alone by every command, 16 clients pausing and resuming 16 branches of one
// family took as long as one client doing all of it, 7.7 times as long as on
// 16 families, and a checkpoint of one branch kept every other branch's
// commands waiting for as long as it took.
//
// Taking it can be given up. Takers of the lock alone go before takers that
// would share it and came after them, so that branch commands that keep
// coming do not keep a family's command waiting.
type familyLock struct {
	mu sync.Mutex
	// shared is the number of holders that share the lock, and alone whether
	// one holds it alone.
	shared int
	alone  bool
	// waitingAlone is the number of takers waiting to take the lock alone.
	waitingAlone int
	// branches are the branches whose locks the holders that share the
	// lock hold.
	branches map[string]struct{}
	// released is closed, and replaced, when the lock, or a branch's, is
	// released.
	released chan struct{}
}

func newFamilyLock() *familyLock {
	return &familyLock{branches: make(map[string]struct{}), released: make(chan struct{})}
}

// lock takes l alone if branches is nil, and otherwise shared, with the locks
// of branches, which it takes at once, unless gone is closed first. It
// reports whether it took them.
func (l *familyLock) lock(branches []string, gone <-chan struct{}) bool {
	alone := branches == nil
	l.mu.Lock()
	if alone {
		l.waitingAlone++
	}
	for !l.takeLocked(branches) {
		released := l.released
		l.mu.Unlock()
		select {
		case <-released:
			l.mu.Lock()
		case <-gone:
			l.mu.Lock()
			if alone {
				// Takers that would share the lock may have waited for
				// this one.
				l.waitingAlone--
				l.releasedLocked()
			}
			l.mu.Unlock()
			return false
		}
	}
	l.mu.Unlock()
	return true
}

// tryLock takes l alone, if no one holds it or waits for it.
func (l *familyLock) tryLock() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waitingAlone != 0 {
		return false
	}
	l.waitingAlone++
	if l.takeLocked(nil) {
		return true
	}
	l.waitingAlone--
	return false
}

// takeLocked takes l as lock does, if it can now.
//
// Preconditions: l.mu is locked. If branches is nil, the caller counts in
// l.waitingAlone, which takeLocked uncounts if it takes the lock.
func (l *familyLock) takeLocked(branches []string) bool {
	if l.alone {
		return false
	}
	if branches == nil {
		if l.shared != 0 {
			return false
		}
		l.waitingAlone--
		l.alone = true
		return true
	}
	if l.waitingAlone != 0 {
		return false
	}
	for _, branch := range branches {
		if _, held := l.branches[branch]; held {
			return false
		}
	}
	l.shared++
	for _, branch := range branches {
		l.branches[branch] = struct{}{}
	}
	return true
}

// unlock releases what lock took, given the same branches.
func (l *familyLock) unlock(branches []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if branches == nil {
		l.alone = false
	} else {
		l.shared--
		for _, branch := range branches {
			delete(l.branches, branch)
		}
	}
	l.releasedLocked()
}

// releasedLocked wakes the takers waiting for l.
//
// Preconditions: l.mu is locked.
func (l *familyLock) releasedLocked() {
	close(l.released)
	l.released = make(chan struct{})
}
