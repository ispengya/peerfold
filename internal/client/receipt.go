package client

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/ispengya/peerfold/internal/proto"
)

// Receipts live for one owner connection. Absence (including eviction) is
// unknown, never permission to reissue the operation.
type receipt struct {
	Path string
	ID   proto.CommitID
}
type receiptLog struct {
	mu      sync.Mutex
	pending map[string]string
	entries *simplelru.LRU[string, receipt]
}

func (l *receiptLog) lookup(id string) (receipt, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		return receipt{}, false
	}
	return l.entries.Peek(id)
}
func (l *receiptLog) busy(id, path string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for op, p := range l.pending {
		if op == id || path == p {
			return true
		}
	}
	return false
}
func (l *receiptLog) start(r receipt) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending == nil {
		l.pending = map[string]string{}
	}
	l.pending[r.ID.Operation] = r.Path
}
func (l *receiptLog) finish(r receipt, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.pending, r.ID.Operation)
	if err != nil {
		return
	}
	if l.entries == nil {
		l.entries, _ = simplelru.NewLRU[string, receipt](4096, nil)
	}
	l.entries.Add(r.ID.Operation, r)
}
func commitRecord(b proto.WriteBody) receipt {
	return receipt{b.Path, proto.CommitID{Operation: b.Operation, Expected: *b.ExpectedRevision, Result: b.ResultRevision, Owner: b.ExpectedOwner, Durable: b.Durability != proto.WriteDurabilityRelaxed}}
}
func (c *fileService) receiptReply(req proto.ReadBody) (json.RawMessage, error) {
	r, ok := c.receipts.lookup(req.Receipt.Operation)
	if !ok || r.Path != req.Path || r.ID != *req.Receipt {
		return nil, fmt.Errorf("unknown write receipt")
	}
	// Never install an old acknowledgement after a later publication.
	current, err := c.fs.Revision(shareOf(req.Path), restOf(req.Path))
	if err != nil || current != r.ID.Result {
		return nil, revisionConflict()
	}
	return json.Marshal(r.ID)
}
func verifyBody(expected string, receive func(io.Writer) error) func(io.Writer) error {
	return func(dst io.Writer) error {
		size, err := proto.RevisionSize(expected)
		if err != nil || expected == "" {
			return fmt.Errorf("invalid result revision")
		}
		h := sha256.New()
		remaining := size
		if err := receive(appendWriter{io.MultiWriter(dst, h), &remaining}); err != nil {
			return err
		}
		if remaining != 0 || fmt.Sprintf("%x:%d", h.Sum(nil), size) != expected {
			return fmt.Errorf("commit content mismatch")
		}
		return nil
	}
}
