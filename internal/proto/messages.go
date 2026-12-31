package proto

import "encoding/json"

// Envelope is the payload of a control frame: a request, a response, or an
// error, correlated by ID. Body is left as raw JSON so each kind can decode
// into its own struct.
type Envelope struct {
	ID       uint64          `json:"id"`
	Kind     string          `json:"kind"`
	Body     json.RawMessage `json:"body,omitempty"`
	Err      string          `json:"err,omitempty"`
	EOF      bool            `json:"eof,omitempty"`
	Revision string          `json:"revision,omitempty"`
}

// Control message kinds. Every kind is a plain string so it can travel in
// Envelope.Kind unchanged.
const (
	KindHello      = "hello"
	KindHelloOK    = "hello_ok"
	KindTreeBatch  = "tree_batch"
	KindTreeDone   = "tree_done"
	KindEvent      = "event"
	KindSnapshot   = "snapshot"
	KindSnapshotOK = "snapshot_ok"
	KindList       = "list"
	KindListOK     = "list_ok"
	KindRead       = "read"
	// KindReadOK is a client's answer to a read request. It is a kind of its own
	// because request and answer travel in opposite directions on the same
	// connection and are otherwise the same shape: an answer carries no body, but
	// neither does a request whose body failed to encode.
	KindReadOK = "read_ok"
	// A conditional metadata probe uses ReadBody but has just one reply
	// control frame, even on error. It never starts a content stream.
	KindProbe   = "probe"
	KindProbeOK = "probe_ok"
	KindWrite   = "write"
	// KindWriteOK is a client's answer to a write request. Every write — put,
	// create, mkdir, remove, rename — is answered with this one kind, because
	// the answer carries nothing but "it worked" or the reason it did not, and
	// the request already said which operation it was. It is a kind of its own
	// for the same reason as KindReadOK: request and answer travel in opposite
	// directions on one connection and are otherwise identical in shape.
	KindWriteOK = "write_ok"
	KindMkdir   = "mkdir"
	KindRename  = "rename"
	KindRemove  = "remove"
	KindChtimes = "chtimes"
	KindChmod   = "chmod"
	KindSymlink = "symlink"
	KindLink    = "link"

	// KindViewers asks the server which mounts are currently attached to it.
	// It is answered with KindViewersOK, whose body lists them. The question is
	// how `peerfold status` sees a mount running on another machine: the mount
	// is a viewer, and no local pid file can describe a process elsewhere.
	KindViewers   = "viewers"
	KindViewersOK = "viewers_ok"

	// KindClients asks the server which suppliers are connected. It is the
	// other half of the status view: a mount can be started on one machine,
	// a client on another, and status should describe both from anywhere.
	KindClients   = "clients"
	KindClientsOK = "clients_ok"

	// KindBye is a peer telling the server it is about to leave. The socket
	// closing would say the same thing eventually, but a client that is
	// stopping gracefully wants the withdrawal to happen while it can still
	// wait for confirmation, so the next start does not race the server still
	// believing the old name is connected.
	KindBye   = "bye"
	KindByeOK = "bye_ok"
)

// Unknown modes must be rejected before publication.
const (
	// WriteModePut replaces the target, creating it if it is absent. This is
	// what `peerfold put` sends.
	WriteModePut = "put"
	// WriteModeCreate refuses if the name is taken. This is `peerfold put
	// --exclusive`, for a caller that must not clobber a file it did not know
	// was there.
	WriteModeCreate = "create"
	// A distinct mode prevents older peers from treating a suffix as a whole file.
	WriteModePatch    = "patch-conditional"
	CommitUnavailable = "owner does not support verified-commit-v1"
	WriteModeAppend   = "append-conditional"
	AppendUnavailable = "owner does not support append-conditional"
)

// Roles a client declares in its hello. A viewer dials in to observe the
// aggregated tree without offering shares of its own.
const (
	RoleClient = "client"
	RoleViewer = "viewer"
)

// HelloBody is the first message a client sends.
type HelloBody struct {
	Capabilities []string `json:"capabilities,omitempty"`
	Name         string   `json:"name"`
	Role         string   `json:"role"`
	Shares       []string `json:"shares"`
	Aggregate    bool     `json:"aggregate"`

	// MountPoint is set by a mount viewer: the directory it exposes on its
	// own machine. It is what distinguishes a mount from the short-lived
	// viewer a command like `peerfold ls` opens, and an ordinary viewer leaves
	// it empty. Older servers ignore it, which is why it is omitempty.
	MountPoint string `json:"mount_point,omitempty"`

	// Watch asks to be registered for pushed updates. It is nil for every
	// existing peer, which means true: a viewer has always watched. Only a
	// connection opened purely to carry parallel reads sets it to false, so the
	// server does not build and send event batches to a peer that never reads
	// them.
	Watch *bool `json:"watch,omitempty"`

	// Compress asks to compress data frames on this connection. Both ends of a
	// connection have to agree before either sends a compressed frame, so an
	// older peer, which omits the field and would not understand the frame,
	// simply keeps talking in plain data frames.
	//
	// Only data streams are compressed — file content and listing bodies.
	// Control envelopes are not, which keeps the handshake and any future
	// credential exchange out of a compressor.
	Compress bool `json:"compress,omitempty"`

	// Token is the caller's bearer credential when the server requires one.
	// It travels in a control frame, which is never compressed, and only on a
	// TLS connection: the server refuses to enable authentication without TLS.
	// It is empty for a server running in its explicit insecure mode.
	Token string `json:"token,omitempty"`
}

// Watching reports whether the hello asked to receive pushed updates. The
// absent field means yes, so an older viewer keeps working unchanged.
func (h HelloBody) Watching() bool {
	return h.Watch == nil || *h.Watch
}

// HelloOKBody answers a hello. Aggregate reports the server's ruling: a second
// client asking to aggregate is downgraded to a plain supplier rather than
// rejected.
type HelloOKBody struct {
	Capabilities []string `json:"capabilities,omitempty"`
	Name         string   `json:"name"`
	Aggregate    bool     `json:"aggregate"`

	// Compress is the server's ruling on the connection's compression. True
	// means both directions of this connection may carry compressed data
	// frames. A client that asked and gets false — an older server, or one
	// configured not to compress — sends plain frames.
	Compress bool `json:"compress,omitempty"`

	// IssuedToken is set only when the hello carried the server's enrollment
	// secret and the server created a per-name token for this machine. The
	// client stores it and uses it for every later connection; the enrollment
	// secret is not needed after this answer.
	IssuedToken string `json:"issued_token,omitempty"`
}

// NodeJSON mirrors node.Node for the wire, so the two encode identically and
// an index update can be carried without a translation layer. Its field types
// must stay in step with node.Node.
type NodeJSON struct {
	NoUnixOwner bool   `json:"no_unix_owner,omitempty"`
	Ino         uint64 `json:"ino,omitempty"`
	Dev         uint64 `json:"dev,omitempty"`
	Ctime       int64  `json:"ctime,omitempty"`
	Uid         uint32 `json:"uid,omitempty"`
	Gid         uint32 `json:"gid,omitempty"`
	Nlink       uint32 `json:"nlink,omitempty"`
	Path        string `json:"path"`
	Kind        uint8  `json:"kind"`
	Size        int64  `json:"size"`
	Mode        uint32 `json:"mode"`
	Mtime       int64  `json:"mtime"`
}

// TreeBatchBody carries one batch of a client's scanned tree. A large tree is
// several of these, and the server indexes each batch as it arrives rather than
// waiting for the end, so the aggregated tree grows while the upload runs.
type TreeBatchBody struct {
	Nodes []NodeJSON `json:"nodes"`
}

// TreeDoneBody closes a tree upload and lists the share names the client
// declared. It is the last message of an upload, and the server's reply to it
// is the upload's acknowledgement.
type TreeDoneBody struct {
	Shares []string `json:"shares"`
}

// ListBody asks for one directory of the aggregated tree.
type ListBody struct {
	Client string `json:"client"`
	Path   string `json:"path"`
}

// ListOKBody is the directory listing itself.
type ListOKBody struct {
	Nodes []NodeJSON `json:"nodes"`
}

// MaxOpenBytes bounds the optional complete file attached to an OPEN probe.
const MaxOpenBytes = 16 << 10
const AttributesUnchanged = "attributes-unchanged"

// ReadBody asks the owning client for a byte range of a file.
type ReadBody struct {
	Probes  []AttributeProbe `json:"probes,omitempty"`
	Receipt *CommitID        `json:"receipt,omitempty"`
	// Older owners ignore this hint and send full attributes.
	IfAttributes string `json:"if_attributes,omitempty"`
	// WithSmallFile is a hint on a metadata query. Older owners ignore it
	// and return the usual empty data stream. N remains zero for those peers.
	WithSmallFile bool   `json:"with_small_file,omitempty"`
	MetadataOnly  bool   `json:"metadata_only,omitempty"`
	LinkTarget    bool   `json:"link_target,omitempty"`
	VersionOnly   bool   `json:"version_only,omitempty"`
	Client        string `json:"client"`
	Path          string `json:"path"`
	Off           int64  `json:"off"`
	// N is the largest number of bytes wanted, or negative for "to the end of
	// the file". It is an int rather than an int64 because it reaches the
	// owner's filesystem layer as a count, not an offset.
	N int `json:"n"`
}

// ValidProbe also makes it safe to forward the body as a legacy read.
func (b ReadBody) ValidProbe() bool {
	if len(b.Probes) > 0 {
		if len(b.Probes) > MaxProbes || b.Path != "" || b.IfAttributes != "" {
			return false
		}
		for _, p := range b.Probes {
			if p.Path == "" || len(p.Path) > 4096 || p.Key == "" || len(p.Key) > 128 {
				return false
			}
		}
	} else if b.Path == "" || b.IfAttributes == "" {
		return false
	}
	return b.Client != "" && b.Receipt == nil && b.MetadataOnly &&
		!b.WithSmallFile && !b.LinkTarget && !b.VersionOnly && b.Off == 0 && b.N == 0
}

// WriteBody announces a write-back to the owning client. Content
// follows as a data stream on the same ID, exactly as a read's content does, so
// a put does not have to fit in one frame.
//
// Path is share-relative on the owner ("Documents/a.txt"), and the owner splits
// it into a share name and a path within that share the same way it does for a
// read.
//
// Mode distinguishes a complete replacement, exclusive create and verified
// suffix or range updates.
type WriteBody struct {
	Operation string      `json:"operation,omitempty"`
	Patch     *PatchRange `json:"patch,omitempty"`
	// Binds the complete output for append, patch and verified commits.
	ResultRevision string `json:"result_revision,omitempty"`
	ExpectedOwner  uint64 `json:"expected_owner,omitempty"`
	// A non-nil expected revision requires conditional publication. Empty
	// requires the destination to be absent. Omission preserves CLI overwrite.
	ExpectedRevision *string `json:"expected_revision,omitempty"`
	Client           string  `json:"client"`
	Path             string  `json:"path"`
	Mode             string  `json:"mode"`
	// Durability says whether the owner must flush the bytes to stable storage
	// before publishing the name. The zero value means "durable", which keeps
	// the promise an older viewer relied on; a newer viewer sends "relaxed" for
	// an ordinary close and "durable" only when the caller asked for fsync.
	// An owner that does not know the field ignores it and keeps syncing.
	Durability string `json:"durability,omitempty"`
}

const (
	CapMetadataSnapshot = "metadata-snapshot-v1"
	CapBatchProbe       = "batch-probe-v1"
	CapCommit           = "verified-commit-v1"
	CapProbe            = "attribute-probe-v1"
	CapAppend           = "append-conditional-v1"
	CapConditionalWrite = "conditional-write-v1"
	CapChtimes          = "chtimes-v1"
	CapResync           = "resync-v1"
	CapSymlink          = "relative-symlink-v1"
	CapHardlink         = "contained-hardlink-v1"
	CapExtraTime        = "extra-time-v1"
)

func Capabilities() []string {
	return []string{CapBatchProbe, CapCommit, CapMetadataSnapshot, CapProbe, CapConditionalWrite, CapAppend, CapChtimes, CapResync, CapSymlink, CapHardlink, CapExtraTime}
}

type SymlinkBody struct {
	Client string `json:"client"`
	Path   string `json:"path"`
	Target string `json:"target"`
}

// FileTime preserves explicit epoch zero, NOW and OMIT without ambiguity.
type FileTime struct {
	Sec  int64  `json:"sec,omitempty"`
	Nsec int64  `json:"nsec,omitempty"`
	Mode string `json:"mode,omitempty"`
}

type ChtimesBody struct {
	Extra  string   `json:"extra,omitempty"`
	Client string   `json:"client"`
	Path   string   `json:"path"`
	Atime  FileTime `json:"atime"`
	Mtime  FileTime `json:"mtime"`
}

// Write durability values. Empty means the legacy behaviour, which is durable.
const (
	WriteDurabilityDurable = "durable"
	WriteDurabilityRelaxed = "relaxed"
)

// MkdirBody asks the owning client to create a directory.
type MkdirBody struct {
	Client string `json:"client"`
	Path   string `json:"path"`
}

// RenameBody asks the owning client to rename within its own tree.
type RenameBody struct {
	ExpectedSource *string `json:"expected_source,omitempty"`
	ExpectedTarget *string `json:"expected_target,omitempty"`
	Client         string  `json:"client"`
	OldPath        string  `json:"old_path"`
	NewPath        string  `json:"new_path"`
}

// RemoveBody asks the owning client to remove a path.
type RemoveBody struct {
	Client string `json:"client"`
	Path   string `json:"path"`
}

// EventBody is one index update pushed from a client. A node whose Kind is the
// deletion marker (255; node.KindDeleted, added in Task 3) marks a path that no
// longer exists.
//
// Seq is a per-connection monotonic counter, stamped by the sender as each batch
// is enqueued. The mount layer uses it to notice that events were lost: the
// transport is allowed to drop an event when a consumer is slow (viewer.emit does
// exactly that, deliberately), and a drop is not an error anywhere else in the
// system, so without a counter a stale tree is invisible.
//
// It is omitempty so that a sender which does not number its events produces the
// same bytes as before this field existed. Zero means "not numbered" rather than
// "sequence zero", so an older peer's events are not read as a gap of one.
type EventBody struct {
	Resync bool       `json:"resync,omitempty"`
	Seq    uint64     `json:"seq,omitempty"`
	Nodes  []NodeJSON `json:"nodes"`
}

// ViewerInfo describes one mount connected to the server.
//
// It is the server's account of the connection, not the mount's: Name and
// MountPoint are what the mount declared in its hello, while RemoteAddr is
// what the server observed and Since is when it accepted the connection. That
// split means status can report a mount even when the machine running it is
// unreachable by any other route.
type ViewerInfo struct {
	Name       string `json:"name"`
	MountPoint string `json:"mount_point"`
	RemoteAddr string `json:"remote_addr"`
	// Since is Unix seconds. A JSON time would need a time zone and a parser
	// on every peer for no benefit: the only thing anyone does with it is
	// subtract it from now.
	Since int64 `json:"since"`
}

// ViewersOKBody is the answer to KindViewers.
type ViewersOKBody struct {
	Viewers []ViewerInfo `json:"viewers"`
}

// ClientInfo describes one supplier connected to the server.
//
// Like ViewerInfo it is the server's account: Name comes from the client's
// hello, RemoteAddr is what the server observed, and Aggregate is the server's
// ruling rather than the client's request.
type ClientInfo struct {
	Name       string `json:"name"`
	RemoteAddr string `json:"remote_addr"`
	Since      int64  `json:"since"`
	Aggregate  bool   `json:"aggregate,omitempty"`
}

// ClientsOKBody is the answer to KindClients.
type ClientsOKBody struct {
	Clients []ClientInfo `json:"clients"`
}

// SnapshotBody marks the revision boundary; data frames contain bounded node
// batches, with paths in the aggregated namespace.
type SnapshotBody struct {
	Initializing bool   `json:"initializing,omitempty"` // Connected suppliers, no complete tree yet.
	Seq          uint64 `json:"seq"`
	Count        int    `json:"count,omitempty"` // Optional for older senders.
}

type ChmodBody struct {
	Client string `json:"client"`
	Path   string `json:"path"`
	Mode   uint32 `json:"mode"`
}
