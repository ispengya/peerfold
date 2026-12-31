package proto

const MaxProbes = 16
const BatchUnavailable = "owner does not support batch-probe-v1"

type AttributeProbe struct {
	Path string `json:"p"`
	Key  string `json:"k"`
}

// Exactly one of Unchanged, Node or Err must be set for every input.
type ProbeResult struct {
	Unchanged bool      `json:"u,omitempty"`
	Node      *NodeJSON `json:"n,omitempty"`
	Err       string    `json:"e,omitempty"`
}
