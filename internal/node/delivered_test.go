package node_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/shukiv/gniza/internal/cpanel"
	"github.com/shukiv/gniza/internal/job"
	"github.com/shukiv/gniza/internal/node"
	"github.com/shukiv/gniza/internal/nodestore"
	"github.com/shukiv/gniza/internal/panel"
)

// homeFake is a DirectAdmin-style panel: it can write a copy into an
// account's home directory, and its removal of one can be made to fail.
type homeFake struct {
	*cpanel.Fake
	removeErr error
	removes   int
}

func (h *homeFake) DeliverToHome(ctx context.Context, user, from, name string) (string, error) {
	return "/home/" + user + "/gniza-downloads/" + name, nil
}

func (h *homeFake) RemoveFromHome(ctx context.Context, user, path string) error {
	h.removes++
	return h.removeErr
}

// deliveredCopy builds an engine on a home-delivering panel, with one
// finished restore whose copy is old enough to be swept. The account was
// removed, so its identity is retired.
func deliveredCopy(t *testing.T, removeErr error) (*node.Engine, *nodestore.Store, *homeFake, nodestore.Restore) {
	t.Helper()
	root := t.TempDir()
	store, err := nodestore.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	settings := nodestore.DefaultSettings()
	settings.StagingRoot = filepath.Join(root, "staging")
	settings.ResticCache = filepath.Join(root, "cache")
	settings.ConfigDir = filepath.Join(root, "config")
	if err := store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	panelFake := &homeFake{
		Fake:      &cpanel.Fake{Root: filepath.Join(root, "cpanel")},
		removeErr: removeErr,
	}
	engine := newEngineOnPanel(t, store, root, panelFake)

	gone := time.Now().UTC()
	if _, err := store.PutIdentity(nodestore.AccountIdentity{
		Account: "gnzdrill", UID: 1003, RetiredAt: &gone,
	}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-30 * 24 * time.Hour).UTC()
	restore, err := store.PutRestore(nodestore.Restore{
		Account: "gnzdrill", SnapshotID: "abc", Status: job.StatusSuccess,
		QueuedAt: old, FinishedAt: &old,
		DeliveredPath: "/home/gnzdrill/gniza-downloads/gnzdrill-abcdef.tar",
	})
	if err != nil {
		t.Fatal(err)
	}
	return engine, store, panelFake, restore
}

// A copy whose account has been removed has no home directory left to
// remove it from, so it is recorded as gone after one sweep. Retrying it
// every tick logged the same error for ever.
func TestADeliveredCopyOfARemovedAccountIsForgottenAfterOneSweep(t *testing.T) {
	gone := fmt.Errorf("directadmin: resolve account identity: %w", panel.ErrNoSuchAccount)
	engine, store, panelFake, restore := deliveredCopy(t, gone)

	if err := engine.SweepWorkdir(); err != nil {
		t.Fatal(err)
	}
	after, err := store.Restore(restore.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.DeliveredPath != "" {
		t.Errorf("the copy of a removed account is still recorded at %q; it should be "+
			"recorded as gone", after.DeliveredPath)
	}

	// And it is not tried again on the next tick.
	if err := engine.SweepWorkdir(); err != nil {
		t.Fatal(err)
	}
	if panelFake.removes != 1 {
		t.Errorf("the removal was tried %d times, want once", panelFake.removes)
	}
}

// A removal that fails for any reason other than the account being gone
// leaves the copy on disk, so it stays on the record and is tried again.
func TestADeliveredCopyThatCannotBeRemovedIsTriedAgain(t *testing.T) {
	engine, store, panelFake, restore := deliveredCopy(t, errors.New("rm: device busy"))

	for i := 0; i < 2; i++ {
		if err := engine.SweepWorkdir(); err != nil {
			t.Fatal(err)
		}
	}
	after, err := store.Restore(restore.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.DeliveredPath == "" {
		t.Error("a copy that could not be removed was forgotten; it is still on disk")
	}
	if panelFake.removes != 2 {
		t.Errorf("the removal was tried %d times, want once per sweep", panelFake.removes)
	}
}
