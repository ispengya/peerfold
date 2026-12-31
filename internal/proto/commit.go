package proto

// CommitID binds a receipt to one immutable snapshot. The path and owner
// are checked separately. A receipt cannot authorize a subsequent write.
type CommitID struct {
	Operation string `json:"operation"`
	Expected  string `json:"expected"`
	Result    string `json:"result"`
	Owner     uint64 `json:"owner"`
	Durable   bool   `json:"durable"`
}

type PatchRange struct {
	Offset int64 `json:"offset"`
	Length int64 `json:"length"`
}
