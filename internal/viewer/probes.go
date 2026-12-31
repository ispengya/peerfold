package viewer

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ispengya/peerfold/internal/node"
	"github.com/ispengya/peerfold/internal/proto"
)

type probeQueue struct {
	mu             sync.Mutex
	active         map[string]int
	groups         map[string]*probeGroup
	batches, items atomic.Uint64
}
type probeGroup struct {
	calls []*probeCall
	full  chan struct{}
}
type probeCall struct {
	path, rest string
	known      node.Node
	result     node.OpenResult
	err        error
	done       chan struct{}
}

// Never delay the first OPEN. Only overlapping calls can share a sample.
// Detach a batch before sending it so a later call cannot join stale work.
func (p *ConnPool) queueProbe(path string, known node.Node) (node.OpenResult, error) {
	client, rest, err := splitWritePath("metadata", path)
	if err != nil {
		return node.OpenResult{}, err
	}
	q := &p.probes
	q.mu.Lock()
	if q.active == nil {
		q.active = make(map[string]int)
	}
	q.active[client]++
	defer func() {
		q.mu.Lock()
		q.active[client]--
		if q.active[client] == 0 {
			delete(q.active, client)
		}
		q.mu.Unlock()
	}()
	if q.active[client] == 1 || len(rest) > 4096 {
		q.mu.Unlock()
		return p.singleMetadata(path, known, false)
	}
	if q.groups == nil {
		q.groups = make(map[string]*probeGroup)
	}
	call := &probeCall{path: path, rest: rest, known: known, done: make(chan struct{})}
	group := q.groups[client]
	if group == nil || len(group.calls) == proto.MaxProbes {
		group = &probeGroup{full: make(chan struct{})}
		q.groups[client] = group
	}
	group.calls = append(group.calls, call)
	if len(group.calls) == proto.MaxProbes {
		close(group.full)
	}
	leader := len(group.calls) == 1
	q.mu.Unlock()
	if leader {
		// A full batch cannot accept another path. Dispatch immediately.
		select {
		case <-group.full:
		case <-time.After(60 * time.Microsecond):
		}
		q.mu.Lock()
		calls := group.calls
		if q.groups[client] == group {
			delete(q.groups, client)
		}
		q.mu.Unlock()
		if len(calls) == 1 {
			return p.singleMetadata(path, known, false)
		}
		if !p.sendProbes(client, calls) {
			// Legacy peers use the original pool admission limits.
			for _, c := range calls {
				go func() { c.result, c.err = p.singleMetadata(c.path, c.known, false); close(c.done) }()
			}
		} else {
			for _, c := range calls {
				close(c.done)
			}
		}
	}
	<-call.done
	return call.result, call.err
}

func (p *ConnPool) sendProbes(client string, calls []*probeCall) bool {
	select {
	case p.metadataSlots <- struct{}{}:
		defer func() { <-p.metadataSlots }()
	case <-p.done:
		return false
	case <-time.After(500 * time.Millisecond):
		return false
	}
	v, err := p.acquire()
	if err != nil {
		for _, c := range calls {
			c.err = err
		}
		return true
	}
	defer func() { p.release(v, err) }()
	if !v.pc.Supports(proto.CapBatchProbe) {
		return false
	}
	probes := make([]proto.AttributeProbe, len(calls))
	for i, c := range calls {
		probes[i] = proto.AttributeProbe{Path: c.rest, Key: c.known.AttributeKey()}
	}
	req, _ := json.Marshal(proto.ReadBody{Client: client, MetadataOnly: true, Probes: probes})
	err = v.stream(func() error {
		id, err := v.send(proto.KindProbe, req)
		if err != nil {
			return err
		}
		reply, err := v.recv(callTimeout)
		if err != nil {
			return err
		}
		if reply.ID != id || reply.Kind != proto.KindProbeOK || reply.Revision != "" {
			return fmt.Errorf("invalid batch probe reply")
		}
		if reply.Err != "" {
			return businessError(reply.Err)
		}
		return decodeProbes(calls, reply.Body)
	})
	if e, ok := err.(*remoteError); ok && e.message == proto.BatchUnavailable {
		return false
	}
	if err != nil {
		for _, c := range calls {
			c.result = node.OpenResult{}
			c.err = err
		}
	} else {
		p.probes.batches.Add(1)
		p.probes.items.Add(uint64(len(calls)))
	}
	return true
}
func decodeProbes(calls []*probeCall, body []byte) error {
	var items []proto.ProbeResult
	if json.Unmarshal(body, &items) != nil || len(items) != len(calls) {
		return fmt.Errorf("incomplete batch probe reply")
	}
	for i, r := range items {
		c := calls[i]
		n := r.Node
		switch {
		case r.Unchanged && n == nil && r.Err == "":
			c.result.Node = c.known
			c.result.Node.Path = c.rest
		case !r.Unchanged && n == nil && r.Err != "":
			c.err = businessError(r.Err)
		case !r.Unchanged && n != nil && r.Err == "" && n.Path == c.rest && n.Size >= 0 && n.Kind <= uint8(node.KindSymlink):
			c.result.Node = nodeJSONToNodes([]proto.NodeJSON{*n})[0]
		default:
			return fmt.Errorf("invalid batch probe entry %d", i)
		}
	}
	return nil
}
func (p *ConnPool) ProbeStats() (uint64, uint64) {
	return p.probes.batches.Load(), p.probes.items.Load()
}
