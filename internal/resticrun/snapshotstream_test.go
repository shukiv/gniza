package resticrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// largeReceipts writes what restic lists for n completion receipts, the
// last of them vouching for the snapshot named last. It reports how many
// bytes it wrote.
func largeReceipts(t *testing.T, to io.Writer, n int, last string) int {
	t.Helper()
	written := 0
	for i := range n {
		completed := fmt.Sprintf("%064x", i)
		if i == n-1 {
			completed = last
		}
		open := ","
		if i == 0 {
			open = "["
		}
		k, err := fmt.Fprintf(to, `%s{"time":"2026-11-%02dT02:01:00Z","tree":"%064x",`+
			`"paths":["/var/lib/gniza/run/gniza-completion-%d/completed"],"hostname":"uscp","username":"root",`+
			`"tags":[%q,%q],"program_version":"restic 0.17.3","summary":{"backup_start":"2026-11-01T02:01:00Z",`+
			`"backup_end":"2026-11-01T02:01:01Z","files_new":1,"dirs_new":4,"data_blobs":1,"tree_blobs":5,`+
			`"data_added":1873,"data_added_packed":1309,"total_files_processed":1,"total_bytes_processed":65},`+
			`"id":"%064x","short_id":"%08x"}`,
			open, 1+i%28, i, i, CompletionReceiptTag, completedIDPrefix+completed, i+1<<32, i)
		if err != nil {
			t.Fatalf("write the listing: %v", err)
		}
		written += k
	}
	k, err := io.WriteString(to, "]\n")
	if err != nil {
		t.Fatalf("write the listing: %v", err)
	}
	return written + k
}

// On 182.54.236.10 the receipts, one for every backup and kept for good,
// listed past the 8 MiB any command's output was captured under, and from
// then on no restore point on that server could be listed. The receipt
// that matters here is the last one written.
func TestReceiptsPastTheCaptureCapAreReadInFull(t *testing.T) {
	payload := strings.Repeat("ab", 32)
	listed, err := json.Marshal([]Snapshot{{ID: payload, Tags: []string{"account:c1", NeedsCompletionTag}}})
	if err != nil {
		t.Fatal(err)
	}
	wrote := 0
	r := New(Config{RuntimeDir: t.TempDir()}, ExecFunc(func(_ context.Context, cmd Command) (CommandResult, error) {
		if cmd.Stdout == nil {
			t.Fatal("the listing was not asked for as a stream")
		}
		if hasTag(cmd.Args, CompletionReceiptTag) {
			wrote = largeReceipts(t, cmd.Stdout, 14000, payload)
			return CommandResult{}, nil
		}
		_, _ = cmd.Stdout.Write(listed)
		return CommandResult{}, nil
	}))
	snapshots, err := r.Snapshots(t.Context(), completionRepo(t), SnapshotFilter{Tags: []string{"account:c1"}})
	if err != nil {
		t.Fatal(err)
	}
	if wrote <= 8<<20 {
		t.Fatalf("the receipts were only %d bytes, which the old cap held", wrote)
	}
	if len(snapshots) != 1 || !snapshots[0].Complete() {
		t.Errorf("the last receipt was not read: %+v", snapshots)
	}
}

// The same through a real process, whose output arrives through a pipe
// the reader has to keep up with.
func TestASnapshotListingIsReadFromARunningProcess(t *testing.T) {
	dir := t.TempDir()
	listing, err := os.Create(filepath.Join(dir, "snapshots.json"))
	if err != nil {
		t.Fatal(err)
	}
	wrote := largeReceipts(t, listing, 14000, strings.Repeat("cd", 32))
	if err := listing.Close(); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "restic")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec cat \"$(dirname \"$0\")/snapshots.json\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := New(Config{RuntimeDir: t.TempDir(), Binary: script}, &OSExec{})
	snapshots, err := r.rawSnapshots(t.Context(), completionRepo(t), SnapshotFilter{Tags: []string{CompletionReceiptTag}})
	if err != nil {
		t.Fatal(err)
	}
	if wrote <= 8<<20 {
		t.Fatalf("the listing was only %d bytes", wrote)
	}
	if len(snapshots) != 14000 {
		t.Errorf("read %d snapshots of 14000", len(snapshots))
	}
}

// A listing restic did not finish, or never started, is not a short one:
// read as one, a server would have fewer restore points than it has, and
// a backup would lose the receipt that says it was read in full.
func TestAListingThatIsNotWholeIsNotAShortListing(t *testing.T) {
	for said, want := range map[string]error{
		`{"message_type":"exit_error","code":11,"message":"repository is already locked"}`: ErrLocked,
		`{"message_type":"exit_error","code":1,"message":"wrong password"}`:                nil,
		`[{"id":"aaaaaaaaaaaaaaaa","tags":["account:c1"]}`:                                 nil,
		``: nil,
	} {
		r := New(Config{RuntimeDir: t.TempDir()}, ExecFunc(func(_ context.Context, cmd Command) (CommandResult, error) {
			_, _ = cmd.Stdout.Write([]byte(said))
			return CommandResult{}, nil
		}))
		snapshots, err := r.Snapshots(t.Context(), completionRepo(t), SnapshotFilter{})
		if err == nil {
			t.Fatalf("%q was read as a listing: %+v", said, snapshots)
		}
		if want != nil && !errors.Is(err, want) {
			t.Errorf("%q: %v", said, err)
		}
	}

	// And none at all is an answer, whichever way restic says it.
	for _, said := range []string{"[]\n", "null\n"} {
		r := New(Config{RuntimeDir: t.TempDir()}, ExecFunc(func(_ context.Context, cmd Command) (CommandResult, error) {
			_, _ = cmd.Stdout.Write([]byte(said))
			return CommandResult{}, nil
		}))
		if snapshots, err := r.Snapshots(t.Context(), completionRepo(t), SnapshotFilter{}); err != nil || len(snapshots) != 0 {
			t.Errorf("%q: %+v, %v", said, snapshots, err)
		}
	}
}
