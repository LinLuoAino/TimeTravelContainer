// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	ttcbundle "gvisor.dev/gvisor/runsc/ttc/bundle"
)

// A standalone daemon runs commands on different families at once. Each
// family has a lock of its own, which every command that names the family
// takes, and which a long operation keeps while it works, so that the
// family's other commands queue behind it. The lifecycle lock of the data
// root is taken after the families' locks: shared by a command that changes
// only the family it names, and exclusively by any other command, which so
// excludes every command on every family. A cluster node does as a
// standalone daemon does. Each of its family-scoped commands changes its
// family's runtime, record and placements alone, and reconciles only the
// family's placements after (commandReconciledFamilies). A snapshot origin
// that one allocates, for a capture or a repository, is building until the
// capture is over or the repository installs it, and neither the
// reconciliation of the node's origins nor the cleanup of its empty memory
// origins that another runs takes it for a stale one meanwhile; a removal
// rechecks the origins it would abandon with their locks held. With every
// command taking the lifecycle lock alone, a cluster node paused or resumed
// its families 14 times a second however many clients asked.
//
// stats and diff, which read one branch, publishing the metadata of its live
// filesystem first, take the lifecycle lock shared, and no family's lock: a
// reader does not wait for a long operation on its family, other than its
// removal (see waitBusy). Each took the lifecycle lock alone, and every
// command on every other family waited for it.
//
// A command that makes a family, run or create, takes the lifecycle lock
// shared too, and the new family's lock as soon as the family has an ID,
// before anything can name it: see familyMaking. One that would change more
// than the family it makes takes the lifecycle lock alone, as it did, once it
// knows: a daemon made one family at a time, 9 a second on this host's disk
// and 3 a second on a cluster node over the simulated NFS mount, however many
// clients asked, and every command on another family waited for each.

// familyScopedCommands change only the family they name. Removing a family
// also prunes the image roots nothing uses, under the image roots' own lock:
// a command that makes a family and finds its image's root makes the root
// young again under that lock, and a root is pruned only once old.
var familyScopedCommands = map[string]bool{
	"pause": true, "resume": true, "unpause": true, "quarantine": true, "unquarantine": true,
	"kill": true, "stop": true, "start": true, "restart": true, "fork": true,
	"dehydrate": true, "rehydrate": true, "rm": true, "cp": true,
}

// requestFamilies returns the IDs of the families whose locks the command in
// args takes, in the order to take them, and whether it takes the lifecycle
// lock shared. A daemon that has not yet reconciled its families after
// starting takes the lifecycle lock exclusively for every command.
func (s *daemonServer) requestFamilies(backend *runtimeBackend, args []string, claims []daemonPlacementClaim) ([]string, bool) {
	clustered := s.distributedSource != nil || s.clusterCapabilities != nil
	if backend.lockFamily == nil && !clustered {
		return nil, false
	}
	if !s.reconciledRoots(backend) {
		return nil, false
	}
	names := daemonCommandFamilyTargets(args)
	if len(names) == 0 {
		return nil, daemonCommandMakesFamily(args) || daemonCommandReadsBranch(args)
	}
	var ids []string
	if family, ok := claimedFamily(names, claims); ok {
		// A command routed here names its family's ID in its claims, which
		// the node it came through read the family's record for: reading
		// it again was a round trip of the cluster's shared root.
		ids = []string{family}
	} else {
		// A name may be a flag's value, which names no family.
		store := backend.containerStore()
		for _, name := range names {
			if info, err := store.LoadContainer(name); err == nil && !slices.Contains(ids, info.ID) {
				ids = append(ids, info.ID)
			}
		}
		sort.Strings(ids)
	}
	return ids, len(ids) == 1 && familyScopedCommands[daemonCommandName(args)]
}

// branchCommands change only the branches they name of one family, and
// nothing that its branches share: they take the family's lock shared, with
// the locks of those branches (see familyLock).
var branchCommands = map[string]bool{
	"pause": true, "resume": true, "unpause": true, "kill": true,
	"quarantine": true, "unquarantine": true, "cp": true,
}

// requestBranches returns, for a command of branchCommands, or a fork, that
// changes only branches it names of families[0], the one family it names,
// those branches, by the family's ID: their locks are what it takes with its
// family's, shared, on a standalone daemon. For every other command, which
// takes the lock of each family it names alone, it returns nil.
func (s *daemonServer) requestBranches(backend *runtimeBackend, args []string, families []string, shared bool) map[string][]string {
	if len(families) != 1 || !shared {
		return nil
	}
	if s.distributedSource != nil || s.clusterCapabilities != nil {
		// A cluster node's command reconciles its family's placements
		// after it, which commands on the family's other branches would
		// do beside it.
		return nil
	}
	var branches []string
	switch name := daemonCommandName(args); {
	case name == "fork":
		// The source, and the branches it makes, whose names no other
		// command takes meanwhile.
		intent := forkIntentOf(args, nil)
		if intent == nil {
			return nil
		}
		source, err := parseSelector(intent.key.source)
		if err != nil {
			return nil
		}
		branches = append([]string{source.branch}, intent.destinations...)
	case branchCommands[name]:
		branches = commandBranchSelectors(args)
	}
	if len(branches) == 0 {
		return nil
	}
	slices.Sort(branches)
	return map[string][]string{families[0]: slices.Compact(branches)}
}

// branchesLive reports whether the branches that the command in args works on
// of the family with this ID, whose lock it holds shared with theirs, are
// running or paused: a fork's source, and every other command's branches.
func (s *daemonServer) branchesLive(backend *runtimeBackend, args []string, id string) bool {
	var branches []string
	if daemonCommandName(args) == "fork" {
		intent := forkIntentOf(args, nil)
		if intent == nil {
			return false
		}
		source, err := parseSelector(intent.key.source)
		if err != nil {
			return false
		}
		branches = []string{source.branch}
	} else {
		branches = commandBranchSelectors(args)
	}
	info, err := backend.containerStore().LoadContainer(id)
	if err != nil {
		return false
	}
	for _, name := range branches {
		live := slices.ContainsFunc(info.Branches, func(branch ttcbundle.BranchInfo) bool {
			return branch.ID == name && (branch.State == "running" || branch.State == "paused")
		})
		if !live {
			return false
		}
	}
	return true
}

// commandBranchSelectors returns the branches that args, a command's, name as
// FAMILY@BRANCH, or FAMILY@BRANCH:PATH, or nil if one has no branch.
func commandBranchSelectors(args []string) []string {
	if len(args) != 0 && args[0] == "container" {
		args = args[1:]
	}
	var branches []string
	for _, arg := range args[1:] {
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		at := strings.Index(arg, "@")
		if at <= 0 {
			continue
		}
		branch := arg[at+1:]
		if colon := strings.Index(branch, ":"); colon >= 0 {
			branch = branch[:colon]
		}
		if branch == "" {
			return nil
		}
		branches = append(branches, branch)
	}
	return branches
}

// daemonCommandMakesFamily reports whether args make a family, as run and
// create do.
func daemonCommandMakesFamily(args []string) bool {
	switch daemonCommandName(args) {
	case "run", "create":
		return true
	}
	return false
}

// daemonCommandReadsBranch reports whether args read one branch, as stats and
// diff do.
func daemonCommandReadsBranch(args []string) bool {
	switch daemonCommandName(args) {
	case "stats", "diff":
		return true
	}
	return false
}

// familyMaking is how a request that makes a family, holding the lifecycle
// lock shared, makes it beside the commands on other families. Only the
// family's name is another command's to take until the family has an ID,
// which nothing else knows: the name is reserved until the request is done,
// and the family's lock taken once it has the ID, which the request then
// holds as it holds the locks of the families it names.
type familyMaking struct {
	server   *daemonServer
	dataRoot string
	hold     *lifecycleHold
	// exclusive takes the lifecycle lock alone.
	exclusive func() func()
	// holding adds a lock the request takes to those it releases when done.
	holding func(release func())
}

// begin readies the making of the family request asks for. A family that
// changes nothing beside itself - no named volume, published port or device -
// is made under its name's reservation, which begin returns the release of;
// for any other, the request takes the lifecycle lock alone.
func (m *familyMaking) begin(request runRequest) (func(), error) {
	if m == nil {
		return func() {}, nil
	}
	if !request.makesOnlyItsFamily() {
		m.hold.exclusive(m.exclusive)
		return func() {}, nil
	}
	if request.name == "" {
		return func() {}, nil
	}
	key := dataRootKey(m.dataRoot) + "\x00" + request.name
	s := m.server
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	if _, taken := s.namesTaken[key]; taken {
		return nil, fmt.Errorf("container name %q is already in use by a container being made", request.name)
	}
	if s.namesTaken == nil {
		s.namesTaken = make(map[string]struct{})
	}
	s.namesTaken[key] = struct{}{}
	return func() {
		s.mutationMu.Lock()
		delete(s.namesTaken, key)
		s.mutationMu.Unlock()
	}, nil
}

// claim takes the lock of the family with this ID, which b makes, as soon as
// it has the ID. Nothing else knows the ID yet, so nothing holds the lock.
func (m *familyMaking) claim(b *runtimeBackend, id string) error {
	if m == nil {
		return nil
	}
	lock := m.server.familyLock(m.dataRoot, id)
	if !lock.tryLock() {
		return fmt.Errorf("the lock of family %s, being made, is held", id)
	}
	// The request releases its locks once its family runs, if it attaches
	// to it, and again once it is done.
	var once sync.Once
	m.holding(func() { once.Do(func() { lock.unlock(nil) }) })
	b.heldFamilies = append(append([]string(nil), b.heldFamilies...), id)
	return nil
}

// claimer returns the ID claim that b's making of a family passes to the
// store, or nil.
func (m *familyMaking) claimer(b *runtimeBackend) func(string) error {
	if m == nil {
		return nil
	}
	return func(id string) error { return m.claim(b, id) }
}

// claimedFamily returns the family that the claims of a command naming one
// family, names, all name.
func claimedFamily(names []string, claims []daemonPlacementClaim) (string, bool) {
	if len(claims) == 0 || slices.ContainsFunc(names, func(name string) bool { return name != names[0] }) {
		return "", false
	}
	for _, claim := range claims {
		if claim.FamilyID == "" || claim.FamilyID != claims[0].FamilyID {
			return "", false
		}
	}
	return claims[0].FamilyID, true
}

func dataRootKey(dataRoot string) string {
	key := filepath.Clean(dataRoot)
	if absolute, err := filepath.Abs(key); err == nil {
		key = absolute
	}
	return key
}

func (s *daemonServer) lockDataRootShared(dataRoot string) func() {
	lock := s.dataRootLock(dataRoot)
	lock.RLock()
	return lock.RUnlock
}

// familyLock returns the lock of the family with this ID.
func (s *daemonServer) familyLock(dataRoot, id string) *familyLock {
	key := dataRootKey(dataRoot) + "\x00" + id
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	if s.familyLocks == nil {
		s.familyLocks = make(map[string]*familyLock)
	}
	lock := s.familyLocks[key]
	if lock == nil {
		lock = newFamilyLock()
		s.familyLocks[key] = lock
	}
	return lock
}

// lockFamilies takes the locks of the families with these IDs, in order,
// unless gone is closed first: alone, but for a family that branches names
// branches of, whose lock it takes shared with theirs. It returns what
// releases them.
func (s *daemonServer) lockFamilies(dataRoot string, ids []string, branches map[string][]string, gone <-chan struct{}) (func(), bool) {
	type held struct {
		lock     *familyLock
		branches []string
	}
	var locks []held
	release := func() {
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].lock.unlock(locks[i].branches)
		}
		locks = nil
	}
	for _, id := range ids {
		lock := s.familyLock(dataRoot, id)
		if !lock.lock(branches[id], gone) {
			release()
			return func() {}, false
		}
		locks = append(locks, held{lock, branches[id]})
	}
	var once sync.Once
	return func() { once.Do(release) }, true
}

// configureFamilyLocks lets a standalone daemon's backend take one family's
// lock, and the lifecycle lock shared, for background work on the family.
func (s *daemonServer) configureFamilyLocks(backend *runtimeBackend) {
	if s.distributedSource != nil || s.clusterCapabilities != nil {
		return
	}
	backend.lockFamily = func(id string) func() {
		release, _ := s.lockFamilies(backend.dataRoot, []string{id}, nil, nil)
		return release
	}
	backend.lockSharedLifecycle = func() func() { return s.lockDataRootShared(backend.dataRoot) }
}
