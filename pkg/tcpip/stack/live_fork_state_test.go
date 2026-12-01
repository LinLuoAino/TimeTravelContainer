// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"context"
	"testing"

	"gvisor.dev/gvisor/pkg/tcpip"
)

// A live fork or a rehydration of a sandbox that holds a tun/tap device makes
// the device's NIC again from the saved configuration, which its preserved
// entry, saved with it, must not refuse as a duplicate.
func TestPrepareLiveForkRestoreRemakesTunNICs(t *testing.T) {
	s := New(Options{})
	eth := &fwdTestLinkEndpoint{C: make(chan *PacketBuffer, 1), mtu: 1500, linkAddr: "a"}
	if err := s.CreateNICWithOptions(1, eth, NICOptions{Name: "eth0"}); err != nil {
		t.Fatalf("CreateNICWithOptions(1): %v", err)
	}
	tun := &fwdTestLinkEndpoint{C: make(chan *PacketBuffer, 1), mtu: 1500}
	if err := s.CreateNICWithOptions(2, tun, NICOptions{Name: "tun2", Kind: "tun"}); err != nil {
		t.Fatalf("CreateNICWithOptions(2): %v", err)
	}

	s.SetLiveForkSaveConfig(true)
	config := s.saveSavedConfig()
	s.SetLiveForkSaveConfig(false)
	s.loadSavedConfig(context.Background(), config)
	if err := s.PrepareLiveForkRestore(); err != nil {
		t.Fatalf("PrepareLiveForkRestore: %v", err)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, id := range []tcpip.NICID{1, 2} {
		if _, ok := s.nics[id]; !ok {
			t.Errorf("NIC %d was not made again", id)
		}
	}
	if n, ok := s.preservedNICs[2]; !ok || n != s.nics[2] {
		t.Errorf("tun NIC 2 is not preserved as the NIC made again")
	}
	if _, ok := s.preservedNICs[1]; ok {
		t.Errorf("NIC 1 is preserved, though not a tun NIC")
	}
}
