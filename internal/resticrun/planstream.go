package resticrun

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// maxPlanBytes is how much of a retention plan is read before it is
// given up on. restic names every snapshot three times over in one, with
// its paths and its summary each time, so a repository of six thousand
// snapshots says tens of megabytes; this is room for a hundred times
// that, and a bound all the same.
const maxPlanBytes = 1 << 30

// errPlanTooLarge is a plan that went past maxPlanBytes.
var errPlanTooLarge = errors.New("resticrun: the retention plan was too large to read in full")

// maxListingBytes is how much of a snapshot listing is read before it is
// given up on. A completion receipt says about 800 bytes in one, and
// receipts are kept for good, so this is room for over a million.
const maxListingBytes = 1 << 30

// errListingTooLarge is a snapshot listing that went past maxListingBytes.
var errListingTooLarge = errors.New("resticrun: the snapshot listing was too large to read in full")

// newPlanStream reads a retention plan as restic writes it.
//
// It used to be captured whole and then parsed, under the cap every
// command's output is captured under. On a repository where retention
// had not run for three weeks the plan was larger than the cap, so the
// plan could not be read, so retention could not run, so the plan grew.
// Read as it arrives, what is kept is a line for each snapshot and not
// what restic said about it.
func newPlanStream() *listStream[retentionGroupJSON] {
	return newListStream(decodeForgetGroups, maxPlanBytes, errPlanTooLarge)
}

// newSnapshotStream reads "restic snapshots --json" as restic writes it.
//
// The same cap, the same way round: the completion receipts are kept for
// good, one for every backup, so the listing of them only grows. On
// 182.54.236.10 it passed 8 MiB in November, and from then on nothing on
// that server could list a restore point: not the pages, not a restore,
// not retention.
func newSnapshotStream() *listStream[Snapshot] {
	return newListStream(decodeSnapshots, maxListingBytes, errListingTooLarge)
}

// listStream reads a JSON array restic is writing, an element at a time.
type listStream[T any] struct {
	writer *io.PipeWriter
	done   chan struct{}
	decode func(io.Reader) ([]T, error)

	items []T
	read  int64
	err   error
}

func newListStream[T any](decode func(io.Reader) ([]T, error), limit int64, tooLarge error) *listStream[T] {
	reader, writer := io.Pipe()
	stream := &listStream[T]{writer: writer, done: make(chan struct{}), decode: decode}
	go func() {
		defer close(stream.done)
		counted := &countingReader{from: reader, limit: limit}
		stream.items, stream.err = decode(counted)
		// Whatever is left is read and dropped: restic is writing into
		// this, and would wait for ever on a reader that had gone.
		_, _ = io.Copy(io.Discard, reader)
		stream.read = counted.read
		if counted.over {
			stream.items, stream.err = nil, tooLarge
		}
	}()
	return stream
}

func (s *listStream[T]) Write(p []byte) (int, error) { return s.writer.Write(p) }

// finish says what was read once restic has exited. captured is what the
// command's own result carries, which is where the output is when
// whatever ran restic did not write it to the stream.
func (s *listStream[T]) finish(captured []byte) ([]T, error) {
	_ = s.writer.Close()
	<-s.done
	if s.read == 0 && len(bytes.TrimSpace(captured)) > 0 {
		return s.decode(bytes.NewReader(captured))
	}
	return s.items, s.err
}

// countingReader stops a reader at a limit and remembers that it did.
type countingReader struct {
	from  io.Reader
	limit int64
	read  int64
	over  bool
}

func (c *countingReader) Read(p []byte) (int, error) {
	if c.read >= c.limit {
		c.over = true
		return 0, errPlanTooLarge
	}
	if remaining := c.limit - c.read; int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := c.from.Read(p)
	c.read += int64(n)
	return n, err
}

// decodeForgetGroups reads what "restic forget --json" said, one group
// at a time.
//
// restic writes one of two things: the plan, as an array of groups, or a
// single object saying why it could not run at all. The second is what a
// stale lock looks like, and reading it as an empty plan would report
// nothing to remove for a repository whose retention has never run.
func decodeForgetGroups(from io.Reader) ([]retentionGroupJSON, error) {
	reader := bufio.NewReader(from)
	first, err := firstByte(reader)
	if errors.Is(err, io.EOF) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resticrun: read the retention plan: %w", err)
	}
	decoder := json.NewDecoder(reader)
	if first == '{' {
		return nil, refusal(decoder, "forget")
	}
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("resticrun: read the retention plan: %w", err)
	}
	var groups []retentionGroupJSON
	for decoder.More() {
		var group retentionGroupJSON
		if err := decoder.Decode(&group); err != nil {
			return nil, fmt.Errorf("resticrun: read the retention plan: %w", err)
		}
		groups = append(groups, group)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("resticrun: read the retention plan: %w", err)
	}
	return groups, nil
}

// decodeSnapshots reads what "restic snapshots --json" said, one snapshot
// at a time.
//
// Unlike a plan, saying nothing at all is not an answer: restic lists no
// snapshots as "[]", and a listing read as empty is a server with no
// restore points.
func decodeSnapshots(from io.Reader) ([]Snapshot, error) {
	reader := bufio.NewReader(from)
	first, err := firstByte(reader)
	if errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("resticrun: restic listed no snapshots and said nothing")
	}
	if err != nil {
		return nil, fmt.Errorf("resticrun: read the snapshot listing: %w", err)
	}
	decoder := json.NewDecoder(reader)
	switch first {
	case '{':
		return nil, refusal(decoder, "snapshots")
	case 'n':
		// "null", which the listing this replaced read as none, and
		// which a restic older than the one tried here may say.
		var none []Snapshot
		if err := decoder.Decode(&none); err != nil || none != nil {
			return nil, fmt.Errorf("resticrun: read the snapshot listing: %v", err)
		}
		return []Snapshot{}, nil
	}
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("resticrun: read the snapshot listing: %w", err)
	}
	snapshots := []Snapshot{}
	for decoder.More() {
		var snapshot Snapshot
		if err := decoder.Decode(&snapshot); err != nil {
			return nil, fmt.Errorf("resticrun: read the snapshot listing: %w", err)
		}
		snapshots = append(snapshots, snapshot)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("resticrun: read the snapshot listing: %w", err)
	}
	return snapshots, nil
}

// refusal reads the single object restic writes in place of an answer
// when it could not run at all. A stale lock is the usual one.
func refusal(decoder *json.Decoder, command string) error {
	var failure struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := decoder.Decode(&failure); err == nil && failure.Message != "" {
		if failure.Code == exitLocked {
			return fmt.Errorf("%w: %s: %s", ErrLocked, command, failure.Message)
		}
		return fmt.Errorf("resticrun: %s: %s", command, failure.Message)
	}
	return fmt.Errorf("resticrun: %s said something unreadable", command)
}

// firstByte is the first byte that is not white space, left unread.
func firstByte(reader *bufio.Reader) (byte, error) {
	for {
		next, err := reader.ReadByte()
		if err != nil {
			return 0, err
		}
		switch next {
		case ' ', '\t', '\r', '\n':
			continue
		}
		return next, reader.UnreadByte()
	}
}
