package client

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/ispengya/peerfold/internal/logging"
	"github.com/ispengya/peerfold/internal/proto"
)

const (
	// dialTimeout bounds connecting and the handshake.
	dialTimeout = 10 * time.Second
	// ackTimeout bounds a wait for a reply that is actually outstanding. It is
	// generous because a server may be reading a large tree, but finite because
	// a server that goes quiet must fail the call rather than hang the client.
	ackTimeout = 30 * time.Second
	// idleTimeout is the read loop's backstop when nothing is outstanding. It
	// exists so a request that arrives while the loop is parked still has a
	// point at which the loop notices a dead connection; it is far longer than
	// ackTimeout because an idle supplier is a normal, long-lived state.
	idleTimeout = 15 * time.Minute
	// maxBatchBody is the largest body a tree batch may encode to.
	//
	// Half of one frame's payload, not all of it: the envelope around the body
	// costs bytes too, and a batch that only just fits would be refused by the
	// frame writer with the tree already half sent.
	maxBatchBody = proto.MaxPayload / 2

	// DefaultShutdownGrace is how long Shutdown waits for requests already in
	// flight. It is shorter than the stop command's own grace, so the process
	// gets to say goodbye rather than being killed halfway through.
	DefaultShutdownGrace = 5 * time.Second

	// byeTimeout bounds the wait for the server's acknowledgement of the
	// goodbye. The connection close that follows withdraws the tree anyway, so
	// a server that has stopped answering is not worth waiting longer for.
	byeTimeout = 2 * time.Second
)

// errShuttingDown is the answer a forwarded request gets once Shutdown has
// started and the request was not already being served.
//
// It is different from a transport failure: the connection is healthy and the
// data is intact, this client simply will not start new work. The mount maps it
// to EIO like any other owner-side refusal.
var errShuttingDown = errors.New("client is shutting down")

// errContentTruncated reports that the server said the content of a write
// stopped part-way.
//
// It is a sentinel rather than a message because the write must be abandoned
// when it happens, and that decision is made by whoever asks the sink's verify
// hook: a prefix of a file looks exactly like a whole file to every later
// reader, so publishing it is silent data loss.
var errContentTruncated = errors.New("the content was cut short by the sender")

// Options configures a Client.
type Options struct {
	// Server is the address to dial.
	Server string
	// Name is this client's name in the aggregated tree.
	Name string
	// Shares are the directories this client supplies.
	Shares Shares
	// Aggregate asks to be the client that may also aggregate other clients'
	// trees. The server decides; the reply is what this client believes.
	Aggregate bool
	// Role is the role to claim in the handshake, or "" for an ordinary client.
	//
	// The client package is where the handshake lives, so tests that need to pin
	// what the server does with a role it did not expect dial through here rather
	// than reaching past it.
	Role string
	// OnBatch, when set, is called with the number of nodes uploaded so far.
	OnBatch func(int)
	// OnProgress reports actual filesystem traversal during initialization. It
	// may be called per entry; callers should throttle expensive reporting.
	OnProgress func()
	// Batch is the largest number of nodes in one upload batch, or zero for
	// DefaultBatch.
	Batch int
	// TLSConfig, when set, wraps the connection. The config must pin the
	// server's certificate; identity.ClientTLSConfig builds one.
	TLSConfig *tls.Config
	// Token is the bearer credential sent in the hello. It is only meaningful
	// with TLS, and the server refuses authentication over a plaintext
	// connection.
	Token string
}

// Client is one connection to a server, supplying the trees of its shares.
//
// Exactly one goroutine reads the connection: the read loop started by Dial.
// Everything that arrives — batch acknowledgements, the answer to a request, a
// request to read a file — is dispatched from there, so no two readers ever
// interleave on the same frames.
type Client struct {
	conn        net.Conn
	pc          *proto.Conn
	files       *fileService
	shares      Shares
	name        string
	batch       int
	aggregate   bool
	issuedToken string

	// Watch restarts on this connection must continue the same sequence.
	eventMu  sync.Mutex
	eventSeq uint64

	mu        sync.Mutex
	onBatch   func(int)
	nextID    uint64
	waiting   map[uint64]chan proto.Envelope
	acks      int
	loopErr   error
	closed    bool
	loopEnded chan struct{}
	done      chan struct{}

	// serving counts the forwarded requests the read loop is inside right now.
	// Shutdown waits for it to reach zero, so an upload that has already begun
	// is finished rather than cut off mid-stream.
	serving int
	// draining makes new forwarded requests be refused instead of started.
	// Existing ones are unaffected: they were admitted before this was set.
	draining bool
	// idle is closed when draining is set and serving reaches zero. It is nil
	// when nobody is waiting, and never closed twice: endServe clears it after
	// closing it.
	idle chan struct{}
}

// Dial connects to addr, shakes hands, and starts serving requests.
//
// name is this client's name in the aggregated tree. The shares are what it
// supplies; a client with no shares is legal and supplies an empty tree.
func Dial(opt Options) (*Client, error) {
	opt.Shares.progress = opt.OnProgress
	files := NewFS(opt.Shares)
	if files.initErr != nil {
		_ = files.Close()
		return nil, files.initErr
	}
	owned := false
	defer func() {
		if !owned {
			_ = files.Close()
		}
	}()
	var raw net.Conn
	var err error
	if opt.TLSConfig != nil {
		raw, err = tls.DialWithDialer(&net.Dialer{Timeout: dialTimeout}, "tcp", opt.Server, opt.TLSConfig)
	} else {
		raw, err = net.DialTimeout("tcp", opt.Server, dialTimeout)
	}
	if err != nil {
		return nil, fmt.Errorf("client: dial %s: %w", opt.Server, err)
	}
	c := &Client{
		conn: raw,
		pc:   proto.NewConn(raw),

		shares:    opt.Shares,
		name:      opt.Name,
		batch:     opt.Batch,
		onBatch:   opt.OnBatch,
		waiting:   make(map[uint64]chan proto.Envelope),
		loopEnded: make(chan struct{}),
		done:      make(chan struct{}),
	}

	// The handshake is done inline, before the read loop starts, so there is
	// never a moment with two readers and the name is known before the loop can
	// be asked to serve a read of it.
	if err := raw.SetDeadline(time.Now().Add(dialTimeout)); err != nil {
		raw.Close()
		return nil, fmt.Errorf("client: set deadline: %w", err)
	}
	role := opt.Role
	if role == "" {
		role = proto.RoleClient
	}
	body, err := json.Marshal(proto.HelloBody{
		Capabilities: proto.Capabilities(),
		Name:         opt.Name, Role: role, Aggregate: opt.Aggregate, Shares: opt.Shares.Names(),
		Compress: true, Token: opt.Token,
	})
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("client: encode hello: %w", err)
	}
	if err := c.pc.Send(proto.Envelope{ID: 1, Kind: proto.KindHello, Body: body}); err != nil {
		raw.Close()
		return nil, fmt.Errorf("client: send hello: %w", err)
	}
	env, err := c.recvWithin(dialTimeout)
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("client: read hello reply: %w", err)
	}
	if env.Err != "" {
		raw.Close()
		return nil, fmt.Errorf("client: server refused the handshake: %s", env.Err)
	}
	var ok proto.HelloOKBody
	if len(env.Body) > 0 {
		if err := json.Unmarshal(env.Body, &ok); err != nil {
			raw.Close()
			return nil, fmt.Errorf("client: decode hello reply: %w", err)
		}
	}
	// The server's ruling is what this client answers reads under. Taking it from
	// the reply rather than from the request keeps the two ends agreeing even if
	// the request asked for something the server declined.
	c.name = ok.Name
	c.aggregate = ok.Aggregate

	// Enable compression only after the server has said it accepted the
	// request. An older server omits the field, and a connection that stayed
	// plain is fully supported; that is what keeps mixed versions working.
	if ok.Compress {
		c.pc.SetCompression(true)
	}
	// Enrollment answers with the token this machine uses from now on. The
	// caller persists it; the client itself has no config file to write.
	c.issuedToken = ok.IssuedToken
	if err := raw.SetDeadline(time.Time{}); err != nil {
		raw.Close()
		return nil, fmt.Errorf("client: clear deadline: %w", err)
	}

	c.files = &fileService{conn: c.conn, pc: c.pc, fs: files, name: c.name, shuttingDown: c.shuttingDown}
	owned = true
	go c.readLoop()
	return c, nil
}

// Name is the name the server registered this client under.
func (c *Client) Name() string { return c.name }

// IssuedToken is the per-name token the server issued during enrollment, or ""
// when this connection authenticated with a token it already had. The caller
// should persist it and use it for later connections.
func (c *Client) IssuedToken() string { return c.issuedToken }

// Aggregate reports whether the server accepted this client as the aggregating
// one, which is what lets it serve other clients' trees too.
func (c *Client) Aggregate() bool { return c.aggregate }

// Err reports why the read loop stopped, or nil while it is running.
//
// It exists because the loop's failure is otherwise invisible from outside this
// package: the connection dies, the server withdraws every node this client
// published, and a caller that only holds the *Client has nothing to look at.
// A long-running process that cannot report its own death is worse than one that
// crashes, because it looks healthy.
func (c *Client) Err() error { return c.loopFailure() }

// Done is closed when the read loop has stopped, so a caller can wait on the
// connection ending instead of polling Err.
//
// It is loopEnded, not done: done means the caller closed this client, which is
// the one exit that is not a failure.
func (c *Client) Done() <-chan struct{} { return c.loopEnded }

// SetOnBatch registers a callback for upload progress, called with the number of
// nodes sent so far.
func (c *Client) SetOnBatch(f func(int)) {
	c.mu.Lock()
	c.onBatch = f
	c.mu.Unlock()
}

// onBatchCount reports upload progress, if anyone is listening.
func (c *Client) onBatchCount(n int) {
	c.mu.Lock()
	f := c.onBatch
	c.mu.Unlock()
	if f != nil {
		f(n)
	}
}

// readLoop is the connection's only reader.
//
// Only writes carry an incoming payload and must be consumed inline. Reads
// run independently with bounded admission. Join them before closing roots.
func (c *Client) readLoop() {
	defer close(c.loopEnded)
	defer c.files.fs.Close()
	defer c.files.syncs.wait()
	var reads sync.WaitGroup
	defer reads.Wait()
	defer c.Close()
	slots := make(chan struct{}, 4)
	// A filter can keep a filesystem call blocked even after the server
	// abandons it. Never let those calls stop the sole reader from receiving
	// content requests, writes or acknowledgements. Bound actual disk work.
	metadataSlots := make(chan struct{}, 4)
	for {
		// Park with a deadline. Something outstanding uses the request timeout;
		// nothing outstanding uses the idle backstop, so a request that arrives
		// while the loop is already parked still has a bound.
		timeout := idleTimeout
		if c.anyWaiting() {
			timeout = ackTimeout
		}
		if err := c.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			c.endLoop(err)
			return
		}

		env, err := c.pc.Recv()
		if err != nil {
			if isTimeout(err) && !c.anyWaiting() {
				// Nothing was outstanding, so this is the backstop expiring on
				// an idle connection. Stay up.
				continue
			}
			debugf("client read loop: %v", err)
			c.endLoop(err)
			return
		}

		if (env.Kind == proto.KindRead || env.Kind == proto.KindProbe) && env.ID != 0 {
			received := time.Now()
			var req proto.ReadBody
			decodeErr := json.Unmarshal(env.Body, &req)
			lane := slots
			if env.Kind == proto.KindProbe || (decodeErr == nil && req.MetadataOnly) {
				lane = metadataSlots
				select {
				case lane <- struct{}{}:
				default:
					if err := c.files.sendReadReply(env.Kind, proto.Envelope{ID: env.ID, Err: "owner metadata requests busy"}, nil); err != nil {
						c.endLoop(err)
						return
					}
					continue
				}
			} else {
				select {
				case lane <- struct{}{}:
				case <-c.done:
					return
				}
			}
			c.beginServe()
			reads.Go(func() {
				defer func() { <-lane; c.endServe() }()
				if err := c.files.satisfyRead(env, req, decodeErr, time.Since(received)); err != nil {
					c.endLoop(err)
					_ = c.Close()
				}
			})
			continue
		}
		if isWriteRequest(env.Kind) && env.ID != 0 {
			c.beginServe()
			err := c.files.satisfyWrite(env, c)
			c.endServe()
			if err != nil {
				debugf("client serving a write: %v", err)
				c.endLoop(err)
				return
			}
			continue
		}
		c.deliver(env)
	}
}

// endLoop publishes the loop's failure and releases everything waiting.
//
// The failure is what makes a dead connection fail fast: without it a request
// would wait out its whole timeout to learn what the loop already knew.
func (c *Client) endLoop(err error) {
	c.mu.Lock()
	if c.loopErr == nil {
		c.loopErr = err
	}
	pending := c.waiting
	c.waiting = make(map[uint64]chan proto.Envelope)
	c.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

// deliver hands an envelope to whoever is waiting for its ID.
//
// An envelope with ID 0 and an error is the server's out-of-band diagnostic: it
// answers no request, so it is reported to nothing and the loop ends, since
// whatever produced it has already decided the connection is unusable. A batch
// acknowledgement also carries no ID; it is a flow-control token, counted.
//
// An envelope with an ID nobody is waiting for is dropped rather than treated as
// fatal: the request may have timed out a moment earlier, and a late answer to a
// request that is no longer wanted is not a reason to tear down a working
// connection.
func (c *Client) deliver(env proto.Envelope) {
	if env.ID == 0 {
		if env.Err != "" {
			debugf("server reported: %s", env.Err)
			c.endLoop(fmt.Errorf("server: %s", env.Err))
			return
		}
		c.countAck()
		return
	}
	c.mu.Lock()
	ch, ok := c.waiting[env.ID]
	if ok {
		delete(c.waiting, env.ID)
	}
	c.mu.Unlock()
	if !ok {
		debugf("dropped a reply for unknown request %d", env.ID)
		return
	}
	ch <- env
}

func isWriteRequest(kind string) bool {
	switch kind {
	case proto.KindChmod, proto.KindWrite, proto.KindMkdir, proto.KindRemove, proto.KindRename, proto.KindChtimes, proto.KindSymlink, proto.KindLink:
		return true
	}
	return false
}

// ackCount reads the batch acknowledgement counter.
func (c *Client) ackCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acks
}

// countAck records one batch acknowledgement.
func (c *Client) countAck() {
	c.mu.Lock()
	c.acks++
	c.mu.Unlock()
}

// anyWaiting reports whether the loop has anything outstanding.
func (c *Client) anyWaiting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.waiting) > 0
}

// register records a waiter under an ID.
func (c *Client) register(id uint64, ch chan proto.Envelope) {
	c.mu.Lock()
	c.waiting[id] = ch
	c.mu.Unlock()
}

// unregister drops a waiter.
func (c *Client) unregister(id uint64) {
	c.mu.Lock()
	delete(c.waiting, id)
	c.mu.Unlock()
}

// await waits for a reply, failing on the loop's error or a closed client.
func (c *Client) await(id uint64, ch chan proto.Envelope, what string) (proto.Envelope, error) {
	select {
	case env, ok := <-ch:
		if !ok {
			c.mu.Lock()
			err := c.loopErr
			c.mu.Unlock()
			if err == nil {
				err = fmt.Errorf("the connection closed")
			}
			return proto.Envelope{}, fmt.Errorf("client: %s: %w", what, err)
		}
		return env, nil
	case <-c.done:
		return proto.Envelope{}, fmt.Errorf("client: %s: the client is closed: %w", what, net.ErrClosed)
	}
}

// sendAndWait writes a message that expects a reply and waits for it.
//
// eof marks the message as the end of a sequence.
//
// The waiter is registered before the write, not after. A reply can arrive while
// the sending goroutine is between the two, and a reply with no waiter is
// dropped by the read loop, so registering afterwards would turn a fast server
// into a request that waits out its timeout.
func (c *Client) sendAndWait(kind string, body []byte, eof bool, what string) (proto.Envelope, error) {
	c.mu.Lock()
	if c.loopErr != nil {
		err := c.loopErr
		c.mu.Unlock()
		return proto.Envelope{}, fmt.Errorf("client: %s: connection failed: %w", what, err)
	}
	c.nextID++
	id := c.nextID
	ch := make(chan proto.Envelope, 1)
	c.waiting[id] = ch
	c.mu.Unlock()

	env := proto.Envelope{ID: id, Kind: kind, EOF: eof}
	if body != nil {
		env.Body = body
	}
	if err := c.pc.Send(env); err != nil {
		c.unregister(id)
		return proto.Envelope{}, fmt.Errorf("client: send %s: %w", kind, err)
	}
	return c.await(id, ch, what)
}

// Close drops the connection. The server notices the disconnection and removes
// this client's nodes; there is no goodbye message to send.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	// done is closed before the socket, so anything blocked on a reply is
	// released by the close rather than by the read loop's subsequent failure.
	close(c.done)
	return c.conn.Close()
}

// Shutdown stops accepting new forwarded requests, waits up to grace for the
// ones already being served, says goodbye, and closes the connection.
//
// A plain Close is correct for a process that is going away, but it can cut an
// upload in half and it leaves the server to discover the departure from a
// socket close. Shutdown is the version a signal handler uses: the in-flight
// request finishes, the server acknowledges the withdrawal, and only then does
// the connection go.
//
// The caller is expected to stop its filesystem watcher first. This method
// knows nothing about the watcher, and a change reported after draining starts
// would be sent on a connection that is about to close.
//
// A negative or zero grace means DefaultShutdownGrace. Shutdown is safe to call
// more than once.
func (c *Client) Shutdown(grace time.Duration) error {
	return c.ShutdownSync(nil, grace)
}

// ShutdownSync cancels and joins directory monitoring as part of the same
// shutdown budget. Closing the transport at the deadline also releases a
// watcher publication or goodbye blocked behind another socket writer.
func (c *Client) ShutdownSync(watcher io.Closer, grace time.Duration) error {
	if grace <= 0 {
		grace = DefaultShutdownGrace
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	if c.draining {
		// Another caller is already running the shutdown; closing again is the
		// one thing this one can do without racing the wait below.
		c.mu.Unlock()
		return c.Close()
	}
	c.draining = true
	idle := make(chan struct{})
	if c.serving == 0 {
		close(idle)
	} else {
		c.idle = idle
	}
	c.mu.Unlock()
	started := time.Now()
	deadline := time.AfterFunc(grace+byeTimeout, func() {
		logging.Infof("client shutdown: network deadline reached; closing connection")
		_ = c.Close()
	})
	defer deadline.Stop()
	if watcher != nil {
		logging.Infof("client shutdown: stopping directory monitor")
		if err := watcher.Close(); err != nil {
			logging.Errorf("client shutdown: directory monitor close: %v", err)
		}
		logging.Infof("client shutdown: directory monitor stopped elapsed=%s", time.Since(started))
	}
	remaining := max(time.Duration(0), grace-time.Since(started))
	drainTimer := time.NewTimer(remaining)
	defer drainTimer.Stop()
	logging.Infof("client shutdown: draining requests in_flight=%d", c.servingCount())

	select {
	case <-idle:
	case <-c.done:
	case <-drainTimer.C:
		logging.Infof("client: shutdown grace expired with %d request(s) in flight", c.servingCount())
	}

	logging.Infof("client shutdown: withdrawing shared tree")
	c.sendBye(byeTimeout)
	err := c.Close()
	logging.Infof("client shutdown: connection closed elapsed=%s error=%v", time.Since(started), err)
	return err
}

// beginServe records that the read loop is starting one forwarded request.
func (c *Client) beginServe() {
	c.mu.Lock()
	c.serving++
	c.mu.Unlock()
}

// endServe records that the request is finished, and releases a shutdown that
// was waiting for exactly that.
func (c *Client) endServe() {
	c.mu.Lock()
	c.serving--
	if c.draining && c.serving == 0 && c.idle != nil {
		close(c.idle)
		c.idle = nil
	}
	c.mu.Unlock()
}

// shuttingDown reports whether new forwarded requests should be refused.
func (c *Client) shuttingDown() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.draining
}

// servingCount is used only for the log line about an expired grace.
func (c *Client) servingCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serving
}

// sendBye tells the server this client is leaving and waits, briefly, for the
// acknowledgement.
//
// The wait is bounded and its failure is not returned: the close that follows
// withdraws the tree either way, and a server that is not answering is not a
// reason to hang the shutdown.
func (c *Client) sendBye(timeout time.Duration) {
	c.mu.Lock()
	if c.closed || c.loopErr != nil {
		c.mu.Unlock()
		return
	}
	c.nextID++
	id := c.nextID
	ch := make(chan proto.Envelope, 1)
	c.waiting[id] = ch
	c.mu.Unlock()

	if err := c.pc.Send(proto.Envelope{ID: id, Kind: proto.KindBye}); err != nil {
		c.unregister(id)
		return
	}
	select {
	case <-ch:
	case <-time.After(timeout):
	case <-c.done:
	}
	c.unregister(id)
}

// send writes one control message and returns the ID it was given.
//
// Every send carries an ID: a reply echoes the ID of the request it answers, so
// a client that sent two messages both numbered zero could not tell the replies
// apart.
func (c *Client) send(kind string, body []byte, eof bool) (uint64, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, fmt.Errorf("client: send %s on a closed connection: %w", kind, net.ErrClosed)
	}
	c.nextID++
	id := c.nextID
	c.mu.Unlock()

	env := proto.Envelope{ID: id, Kind: kind, EOF: eof}
	if body != nil {
		env.Body = body
	}
	if err := c.pc.Send(env); err != nil {
		return id, fmt.Errorf("client: send %s: %w", kind, err)
	}
	return id, nil
}

// batchSize is the configured batch size, or the default.
func (c *Client) batchSize() int {
	if c.batch < 1 {
		return DefaultBatch
	}
	return c.batch
}

// waitForAck waits until the batch acknowledgement counter has moved past
// before, failing on a server error or a dead connection.
//
// The counter rather than a message ID, because a batch acknowledgement carries
// no ID: it is a flow-control token, not a reply to a particular batch.
func (c *Client) waitForAck(before int) error {
	deadline := time.Now().Add(ackTimeout)
	for {
		if err := c.loopFailure(); err != nil {
			return fmt.Errorf("client: waiting for a batch acknowledgement: %w", err)
		}
		if c.ackCount() > before {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("client: waiting for a batch acknowledgement: %w", os.ErrDeadlineExceeded)
		}
		select {
		case <-c.done:
			return fmt.Errorf("client: waiting for a batch acknowledgement: the client is closed: %w", net.ErrClosed)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// loopFailure reports the read loop's failure, if it has one.
func (c *Client) loopFailure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loopErr
}

// isTimeout reports whether err is a read deadline expiring, as opposed to the
// connection failing.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// recvWithin reads one envelope, bounding the wait so a server that goes quiet
// fails the call instead of hanging it.
//
// It is for the handshake, where the read loop does not exist yet. Everything
// after the handshake is read by the loop.
func (c *Client) recvWithin(d time.Duration) (proto.Envelope, error) {
	if err := c.conn.SetReadDeadline(time.Now().Add(d)); err != nil {
		return proto.Envelope{}, err
	}
	defer c.conn.SetReadDeadline(time.Time{})
	return c.pc.Recv()
}

// debugf writes a diagnostic line, when PEERFOLD_DEBUG is set.
//
// A client is a long-running process whose failures would otherwise be silent:
// the loop exiting with no explanation is exactly the situation that needs one.
//
// It goes to stderr rather than stdout because the client's stdout is not a log
// stream — there is nothing on it a user parses — and a diagnostic that landed
// there would interleave with whatever a future subcommand prints. The variable
// is consulted per call rather than cached so that long-lived processes and
// tests can turn it on without a restart.
func debugf(format string, args ...any) {
	if os.Getenv("PEERFOLD_DEBUG") == "" {
		return
	}
	fmt.Fprintf(os.Stderr, "peerfold: "+format+"\n", args...)
}
