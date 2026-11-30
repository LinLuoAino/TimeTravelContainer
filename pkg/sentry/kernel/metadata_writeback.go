// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kernel

import (
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/log"
)

// metadataWritebackInterval is how often a started Kernel publishes the file
// metadata that writes left unpublished. TTC's volumes coalesce a written
// file's size and times until close, fsync, sync or a fork (see tmpfs's
// regularFile.diskMetadataDirty): a file that stays open and is never synced,
// as a Kafka log segment, would otherwise lose everything written to it since
// it was opened when its Sentry dies, however long ago it was written. Linux
// bounds that loss: it writes back dirty inodes within seconds and ext4
// commits its journal every 5. So does a Kernel: what it publishes is in the
// volume's journal, which outlives the Sentry, and reaches the host's disk as
// the host writes the journal back.
const metadataWritebackInterval = 5 * time.Second

// metadataWritebackLog warns of failed publications, at most once a minute.
var metadataWritebackLog = log.BasicRateLimitedLogger(time.Minute)

// kernelWriteback publishes a Kernel's unpublished file metadata periodically,
// from start until stop, except while held.
type kernelWriteback struct {
	mu sync.Mutex

	// cond is broadcast when publishing becomes false.
	cond *sync.Cond

	// holds is how many holds are in effect; no publication starts while it
	// is not 0.
	holds int

	// publishing is true while a publication runs.
	publishing bool

	// stopCh is closed to stop the goroutine, which closes doneCh as it
	// ends; both are nil while it does not run.
	stopCh chan struct{}
	doneCh chan struct{}
}

// start runs publish every interval until stop, unless it runs already.
func (w *kernelWriteback) start(interval time.Duration, publish func() error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cond == nil {
		w.cond = sync.NewCond(&w.mu)
	}
	if w.stopCh != nil {
		return
	}
	w.stopCh = make(chan struct{})
	w.doneCh = make(chan struct{})
	go w.loop(interval, publish, w.stopCh, w.doneCh) // S/R-SAFE: hold keeps it from publishing while its Kernel is saved.
}

// stop undoes start, once a publication under way has ended.
func (w *kernelWriteback) stop() {
	w.mu.Lock()
	stopCh, doneCh := w.stopCh, w.doneCh
	w.stopCh, w.doneCh = nil, nil
	w.mu.Unlock()
	if stopCh != nil {
		close(stopCh)
		<-doneCh
	}
}

// hold keeps publications from starting until the returned function is
// called, once any publication under way has ended. Holds may nest.
func (w *kernelWriteback) hold() func() {
	w.mu.Lock()
	if w.cond == nil {
		w.cond = sync.NewCond(&w.mu)
	}
	w.holds++
	for w.publishing {
		w.cond.Wait()
	}
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		w.holds--
		w.mu.Unlock()
	}
}

func (w *kernelWriteback) loop(interval time.Duration, publish func() error, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
		}
		w.mu.Lock()
		if w.holds != 0 {
			w.mu.Unlock()
			continue
		}
		w.publishing = true
		w.mu.Unlock()
		err := publish()
		w.mu.Lock()
		w.publishing = false
		w.cond.Broadcast()
		w.mu.Unlock()
		if err != nil {
			// The next publication tries again; a sync publishes it all
			// the same, or reports the error itself.
			metadataWritebackLog.Warningf("Publishing unpublished file metadata: %v", err)
		}
	}
}

// startMetadataWriteback has k publish its unpublished file metadata every
// metadataWritebackInterval from now on.
//
// Preconditions: k is starting.
func (k *Kernel) startMetadataWriteback() {
	k.writeback.start(metadataWritebackInterval, func() error {
		return k.vfs.PublishFilesystemMetadata(k.SupervisorContext())
	})
}

// stopMetadataWriteback undoes startMetadataWriteback.
func (k *Kernel) stopMetadataWriteback() {
	k.writeback.stop()
}

// holdMetadataWriteback keeps k from publishing file metadata until the
// returned function is called.
func (k *Kernel) holdMetadataWriteback() func() {
	return k.writeback.hold()
}
