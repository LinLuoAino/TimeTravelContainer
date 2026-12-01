// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"flag"
	"fmt"
	"io"
	"slices"
	"sync"

	ttcbundle "gvisor.dev/gvisor/runsc/ttc/bundle"
)

// forkBatches coalesces the fork requests of one source that wait for their
// family's lock. Each request, before it waits, registers what it asks for; the
// request that holds the lock forks, in one runtime fork, its own destinations
// and those of the requests queued behind it with the same options, and those
// requests then find their branches made (see runtimeBackend.forkMany). Forks
// of one family run one at a time: 100 requests at once took 2.6 s, each
// waiting 1.3 s on average, where one fork of 100 destinations takes 0.3 s.
type forkBatches struct {
	mu sync.Mutex
	// pending holds the intents not taken by a batch yet, in arrival order.
	pending map[forkBatchKey][]*forkIntent
}

// forkBatchKey is what requests must share to be forked together.
type forkBatchKey struct {
	// source is the source selector as the request gave it.
	source             string
	paused, quarantine bool
}

// forkIntent is one request's fork: its destinations, and once a batch has
// forked them, the branches or the error.
type forkIntent struct {
	key          forkBatchKey
	destinations []string
	// clientGone is closed when the request's client leaves: a batch leaves
	// such a request's destinations out.
	clientGone <-chan struct{}

	// taken is set, under forkBatches.mu, once a batch includes the intent.
	taken bool
	// done is closed once branches and err are final.
	done     chan struct{}
	branches []Branch
	err      error
}

// forkIntentOf returns the intent of daemon command args if it is a fork that
// may be batched: a fork on this node, with destinations it names, whose
// client is the daemon's own. It returns nil otherwise.
func forkIntentOf(args []string, clientGone <-chan struct{}) *forkIntent {
	if len(args) != 0 && args[0] == "container" {
		args = args[1:]
	}
	if len(args) == 0 || args[0] != "fork" {
		return nil
	}
	fs := flag.NewFlagSet("fork", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	paused := fs.Bool("paused", false, "")
	quarantine := fs.Bool("quarantine", false, "")
	node := fs.String("node", "", "")
	if err := fs.Parse(args[1:]); err != nil || *node != "" || fs.NArg() < 2 {
		return nil
	}
	source, err := parseSelector(fs.Arg(0))
	if err != nil {
		return nil
	}
	destinations := make([]string, 0, fs.NArg()-1)
	for _, value := range fs.Args()[1:] {
		destination, err := parseDestination(source.container, value)
		if err != nil {
			return nil
		}
		destinations = append(destinations, destination.branch)
	}
	return &forkIntent{
		key:          forkBatchKey{source: fs.Arg(0), paused: *paused, quarantine: *quarantine},
		destinations: destinations,
		clientGone:   clientGone,
		done:         make(chan struct{}),
	}
}

// register queues intent for a batch.
func (f *forkBatches) register(intent *forkIntent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending == nil {
		f.pending = make(map[forkBatchKey][]*forkIntent)
	}
	f.pending[intent.key] = append(f.pending[intent.key], intent)
}

// withdraw removes intent from the queue, unless a batch took it: its request
// ends.
func (f *forkBatches) withdraw(intent *forkIntent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !intent.taken {
		f.removeLocked(intent)
	}
}

// take marks intent and the queued intents of its key whose clients are still
// there taken, and returns them, intent first.
func (f *forkBatches) take(intent *forkIntent) []*forkIntent {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeLocked(intent)
	intent.taken = true
	batch := []*forkIntent{intent}
	var left []*forkIntent
	for _, queued := range f.pending[intent.key] {
		select {
		case <-queued.clientGone:
			left = append(left, queued)
			continue
		default:
		}
		queued.taken = true
		batch = append(batch, queued)
	}
	f.setPendingLocked(intent.key, left)
	return batch
}

// release puts intents, which a failed batch took, back in the queue: each
// forks alone when its request holds the lock.
func (f *forkBatches) release(intents []*forkIntent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, intent := range intents {
		intent.taken = false
		f.pending[intent.key] = append(f.pending[intent.key], intent)
	}
}

func (f *forkBatches) removeLocked(intent *forkIntent) {
	queue := f.pending[intent.key]
	if index := slices.Index(queue, intent); index >= 0 {
		f.setPendingLocked(intent.key, slices.Delete(queue, index, index+1))
	}
}

func (f *forkBatches) setPendingLocked(key forkBatchKey, queue []*forkIntent) {
	if len(queue) == 0 {
		delete(f.pending, key)
		return
	}
	f.pending[key] = queue
}

// complete makes intent's outcome final.
func (intent *forkIntent) complete(branches []Branch, err error) {
	intent.branches, intent.err = branches, err
	close(intent.done)
}

// forkBatched forks the destinations of b.forkIntent, which the request asks
// for, holding its family's lock: unless a batch already forked them, together
// with those of the requests queued behind it.
func (b *runtimeBackend) forkBatched(intent *forkIntent, source selector, paused, quarantine bool) ([]Branch, error) {
	b.forkBatches.mu.Lock()
	taken := intent.taken
	b.forkBatches.mu.Unlock()
	if taken {
		// A batch that held the lock before this request forked its
		// destinations; it completes before it releases the lock.
		select {
		case <-intent.done:
			return intent.branches, intent.err
		case <-b.clientGone:
			return nil, fmt.Errorf("client left while %s was forked", source)
		}
	}
	batch := b.forkBatches.take(intent)
	// Each request's destinations are checked as its own fork checks them,
	// and one whose check fails fails alone.
	var info ttcbundle.ContainerInfo
	if len(batch) > 1 {
		var err error
		if _, info, err = b.resolveSelector(source); err != nil {
			b.forkBatches.release(batch[1:])
			batch = batch[:1]
		}
	}
	valid := batch[:1]
	if len(batch) > 1 {
		used := make(map[string]struct{})
		for _, destination := range intent.destinations {
			used[destination] = struct{}{}
		}
		for _, queued := range batch[1:] {
			if err := batchedForkDestinationsRefused(info, queued.destinations, used); err != nil {
				queued.complete(nil, err)
				continue
			}
			for _, destination := range queued.destinations {
				used[destination] = struct{}{}
			}
			valid = append(valid, queued)
		}
	}
	var destinations []string
	for _, batched := range valid {
		destinations = append(destinations, batched.destinations...)
	}
	branches, err := b.forkManyNow(source, destinations, paused, quarantine)
	if err != nil && len(valid) > 1 {
		// The batch failed as a whole: each request forks alone, this one
		// now and the others when they hold the lock.
		b.forkBatches.release(valid[1:])
		branches, err = b.forkManyNow(source, intent.destinations, paused, quarantine)
		intent.complete(branches, err)
		return branches, err
	}
	if err != nil {
		intent.complete(nil, err)
		return nil, err
	}
	offset := 0
	for _, batched := range valid {
		count := len(batched.destinations)
		batched.complete(branches[offset:offset+count], nil)
		offset += count
	}
	return intent.branches, intent.err
}

// batchedForkDestinationsRefused returns why a queued request's fork of
// destinations would be refused before it reached the runtime, by forkMany's
// checks, given the family as info has it and the destinations that requests
// earlier in the batch use.
func batchedForkDestinationsRefused(info ttcbundle.ContainerInfo, destinations []string, used map[string]struct{}) error {
	seen := make(map[string]struct{}, len(destinations))
	for _, destination := range destinations {
		if _, ok := seen[destination]; ok {
			return fmt.Errorf("branch name %q is repeated", destination)
		}
		seen[destination] = struct{}{}
		if _, ok := used[destination]; ok {
			return fmt.Errorf("branch %q already exists", destination)
		}
		for _, existing := range info.Branches {
			if existing.ID == destination {
				return fmt.Errorf("branch %q already exists", destination)
			}
		}
	}
	return nil
}
