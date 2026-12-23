package sitecache

import (
	"context"
	"math"
	"sync/atomic"
)

// purgeGateBlocked is higher than every PostgreSQL generation, so no cached
// entry passes it. The gate's state uses the top bit for that blocked state;
// PostgreSQL generations are signed bigints, so the low bits can remember the
// minimum while the gate is blocked.
const (
	purgeGateBlocked    = math.MaxUint64
	purgeGateBlockedBit = uint64(1) << 63
	purgeGenerationMask = purgeGateBlockedBit - 1
)

// PurgeGate is the in-memory invalidation barrier shared by the purge
// listener and the front door. A hit whose render generation is below the
// gate's minimum is treated as purged; the check adds no database query or
// extra Redis round trip to the request.
type PurgeGate struct {
	state atomic.Uint64
	// publicAPI is the minimum for public API responses. It trails the main
	// minimum after an address-only purge, which leaves them in place. The
	// blocked bit in state covers it too.
	publicAPI atomic.Uint64
}

// NewPurgeGate returns a gate that blocks every hit until the listener
// reconciles the durable purge generations once.
func NewPurgeGate() *PurgeGate {
	gate := &PurgeGate{}
	gate.state.Store(purgeGateBlockedBit)
	return gate
}

// block stops every hit until trust is restored after reconciliation.
func (g *PurgeGate) block() {
	for {
		current := g.state.Load()
		if current&purgeGateBlockedBit != 0 {
			return
		}
		if g.state.CompareAndSwap(current, current|purgeGateBlockedBit) {
			return
		}
	}
}

// require raises the minimum render generation a hit may have. A blocked gate
// stays blocked; reconciliation, not a newer publish, clears that state.
func (g *PurgeGate) require(generation uint64) {
	for {
		current := g.state.Load()
		if current&purgeGenerationMask >= generation {
			return
		}
		if g.state.CompareAndSwap(current, (current&purgeGateBlockedBit)|generation) {
			return
		}
	}
}

// trust opens the gate with generation as its minimum render generation. The
// minimum never moves down, so a store that loses its purge state cannot make
// an older render fresh again.
func (g *PurgeGate) trust(generation uint64) {
	for {
		current := g.state.Load()
		minimum := current & purgeGenerationMask
		if minimum < generation {
			minimum = generation
		}
		if current == minimum || g.state.CompareAndSwap(current, minimum) {
			return
		}
	}
}

// requirePublicAPI raises the minimum render generation of a public API hit.
// Before trust opens a blocked gate, the caller raises this minimum as well.
func (g *PurgeGate) requirePublicAPI(generation uint64) {
	for {
		current := g.publicAPI.Load()
		if current >= generation || g.publicAPI.CompareAndSwap(current, generation) {
			return
		}
	}
}

// minimumFor returns the minimum render generation of a hit tagged tags.
func (g *PurgeGate) minimumFor(tags []string) uint64 {
	minimum := g.minimum()
	if minimum != purgeGateBlocked && len(tags) == 1 && tags[0] == publicAPITag {
		return g.publicAPI.Load()
	}
	return minimum
}

func (g *PurgeGate) minimum() uint64 {
	state := g.state.Load()
	if state&purgeGateBlockedBit != 0 {
		return purgeGateBlocked
	}
	return state
}

// generationGuardStore applies the listener's in-memory purge barrier to a
// shared store. It has no state of its own beyond the gate's atomic integer.
type generationGuardStore struct {
	Store
	gate *PurgeGate
}

func (s *generationGuardStore) Get(ctx context.Context, key string) (Entry, bool, error) {
	entry, ok, err := s.Store.Get(ctx, key)
	if ok && entry.Generation < s.gate.minimumFor(entry.Tags) {
		entry.Purged = true
		entry.Tags = nil
	}
	return entry, ok, err
}
