package vfs

import "io"

// Hooks connects the portable filesystem to its host. Callbacks run without
// the filesystem mutex held and may be called concurrently.
type Hooks struct {
	InvalidatePath func(string) bool
	// OwnerMove rebinds a host file handle after a confirmed external rename.
	OwnerMove func(string, string)
	// Withdraw retires host handles for an owner or share that disappeared.
	Withdraw func(string)
	Discard  func(string)
	GiveUp   func()
}

// SetHooks installs the host callbacks before starting the filesystem.
func (m *FS) SetHooks(h Hooks) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onMove, m.onWithdraw = h.OwnerMove, h.Withdraw
	m.invalidatePath, m.onDiscard, m.onGiveUp = h.InvalidatePath, h.Discard, h.GiveUp
}

// StartWatch starts consuming changes from the current backend.
func (m *FS) StartWatch() { m.startWatch() }

// StopWatch stops and joins the current event consumer.
func (m *FS) StopWatch() { m.stopWatch() }

// FlushAll attempts to save every dirty handle, logging any failures.
func (m *FS) FlushAll() { m.flushAllHandles() }

// InvalidateAll asks the host to revalidate all previously observed paths.
func (m *FS) InvalidateAll() { m.invalidateAll() }

// Close releases the current backend after the host has stopped accepting IO.
// The host must flush buffered writes first if it intends to save them.
func (m *FS) Close() error {
	m.StopWatch()
	m.mu.Lock()
	clear(m.metadataFlights)
	for fh, h := range m.files {
		if h.isClean() {
			m.closeHandle(fh)
		}
	}
	m.mu.Unlock()
	m.cache.clear()
	if c, ok := m.call().(io.Closer); ok {
		return c.Close()
	}
	return nil
}
