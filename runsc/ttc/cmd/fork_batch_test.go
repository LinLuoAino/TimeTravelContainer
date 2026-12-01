// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"slices"
	"testing"

	ttcbundle "gvisor.dev/gvisor/runsc/ttc/bundle"
)

func TestForkIntentOf(t *testing.T) {
	for _, tc := range []struct {
		args         []string
		batched      bool
		destinations []string
		paused       bool
	}{
		{args: []string{"fork", "c@main", "a", "b"}, batched: true, destinations: []string{"a", "b"}},
		{args: []string{"container", "fork", "--paused", "c@main", "a"}, batched: true, destinations: []string{"a"}, paused: true},
		// A generated name, another node, another command, a bad selector,
		// a destination that is not a branch name (the fork refuses them).
		{args: []string{"fork", "c@main"}},
		{args: []string{"fork", "--node", "n2", "c@main", "a"}},
		{args: []string{"rm", "c@main"}},
		{args: []string{"fork", "c", "a"}},
		{args: []string{"fork", "c@main", "c@d"}},
	} {
		intent := forkIntentOf(tc.args, nil)
		if (intent != nil) != tc.batched {
			t.Errorf("forkIntentOf(%q) = %v, want batched %t", tc.args, intent, tc.batched)
			continue
		}
		if intent == nil {
			continue
		}
		if !slices.Equal(intent.destinations, tc.destinations) || intent.key.paused != tc.paused {
			t.Errorf("forkIntentOf(%q) = destinations %q paused %t, want %q %t", tc.args, intent.destinations, intent.key.paused, tc.destinations, tc.paused)
		}
	}
}

// A batch takes the request that holds the lock first, then the queued ones
// with its options whose clients are still there; others stay queued.
func TestForkBatchesTake(t *testing.T) {
	var batches forkBatches
	gone := make(chan struct{})
	close(gone)
	intent := func(source string, paused bool, clientGone <-chan struct{}, destinations ...string) *forkIntent {
		args := []string{"fork"}
		if paused {
			args = append(args, "--paused")
		}
		args = append(append(args, source), destinations...)
		in := forkIntentOf(args, clientGone)
		if in == nil {
			t.Fatalf("no intent for %s %q", source, destinations)
		}
		batches.register(in)
		return in
	}
	first := intent("c@main", false, nil, "a")
	second := intent("c@main", false, nil, "b", "c")
	paused := intent("c@main", true, nil, "d")
	left := intent("c@main", false, gone, "e")
	other := intent("c@other", false, nil, "f")
	withdrawn := intent("c@main", false, nil, "g")
	batches.withdraw(withdrawn)

	batch := batches.take(second)
	if len(batch) != 2 || batch[0] != second || batch[1] != first {
		t.Fatalf("take(second) = %v, want [second first]", batch)
	}
	if !first.taken || !second.taken || paused.taken || left.taken || other.taken || withdrawn.taken {
		t.Fatalf("taken: first %t second %t paused %t left %t other %t withdrawn %t", first.taken, second.taken, paused.taken, left.taken, other.taken, withdrawn.taken)
	}
	// A taken intent's request leaving does not take it out of its batch.
	batches.withdraw(first)
	if !first.taken {
		t.Fatal("withdraw untook an intent a batch took")
	}
	// A failed batch gives its intents back; another batch takes them.
	batches.release([]*forkIntent{first})
	if first.taken {
		t.Fatal("release left an intent taken")
	}
	third := intent("c@main", false, nil, "h")
	if batch := batches.take(third); len(batch) != 2 || batch[0] != third || batch[1] != first {
		t.Fatalf("take(third) = %v, want [third first]", batch)
	}
	if batch := batches.take(paused); len(batch) != 1 {
		t.Fatalf("take(paused) = %v, want [paused]", batch)
	}
}

func TestBatchedForkDestinationsRefused(t *testing.T) {
	info := ttcbundle.ContainerInfo{Branches: []ttcbundle.BranchInfo{{ID: "main"}, {ID: "x"}}}
	used := map[string]struct{}{"a": {}}
	for _, tc := range []struct {
		destinations []string
		refused      bool
	}{
		{destinations: []string{"b", "c"}},
		{destinations: []string{"b", "b"}, refused: true},
		{destinations: []string{"a"}, refused: true},
		{destinations: []string{"x"}, refused: true},
	} {
		if err := batchedForkDestinationsRefused(info, tc.destinations, used); (err != nil) != tc.refused {
			t.Errorf("batchedForkDestinationsRefused(%q) = %v, want refused %t", tc.destinations, err, tc.refused)
		}
	}
}
