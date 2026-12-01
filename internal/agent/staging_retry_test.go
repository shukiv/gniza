package agent

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/shukiv/gniza/internal/cpanel"
	"github.com/shukiv/gniza/internal/panel"
	"github.com/shukiv/gniza/internal/pkgacct"
	"github.com/shukiv/gniza/internal/protocol"
	"github.com/shukiv/gniza/internal/resticrun"
	"github.com/shukiv/gniza/internal/staging"
)

// flakyExport is a panel whose export fails as it is told to, one call at
// a time, and then exports as the fake does.
type flakyExport struct {
	*cpanel.Fake
	fails []error
	calls int
	dirs  []string
}

func (p *flakyExport) Account(context.Context, string) (panel.AccountInfo, error) {
	return panel.AccountInfo{User: "c1", HomeDir: "/home/c1", SizeBytes: 1 << 20}, nil
}

func (p *flakyExport) Stage(ctx context.Context, req panel.StageRequest) (pkgacct.Payload, error) {
	p.calls++
	p.dirs = append(p.dirs, req.StagingDir)
	if p.calls <= len(p.fails) && p.fails[p.calls-1] != nil {
		return pkgacct.Payload{}, p.fails[p.calls-1]
	}
	return p.Fake.Stage(ctx, req)
}

func runFlaky(t *testing.T, fails ...error) (*flakyExport, protocol.JobReport) {
	t.Helper()
	root := t.TempDir()
	executor := resticrun.ExecFunc(func(context.Context, resticrun.Command) (resticrun.CommandResult, error) {
		return resticrun.CommandResult{}, nil
	})
	provider := &flakyExport{Fake: &cpanel.Fake{}, fails: fails}
	worker := New(Config{Provider: provider, Staging: &staging.Manager{Root: root},
		Runner: resticrun.New(resticrun.Config{RuntimeDir: root}, executor), Log: slog.New(slog.DiscardHandler)})
	worker.stagingRetryAfter = 0
	report := worker.RunJob(t.Context(), protocol.JobAssignment{
		JobID: "job", CPanelUser: "c1", PayloadMode: string(pkgacct.ModeMonolithic),
	})
	return provider, report
}

// What DirectAdmin said on .58 on 2026-11-09, when a security plugin
// emptied its scan table in the middle of the dump.
var tableChanged = errors.New(`directadmin: native backup reported an error: error code 1: ` +
	`Database: exporting database "c1_wp": exit status 3: mysqldump: Error 1412: Table definition ` +
	"has changed, please retry transaction when dumping table `wp_wffilemods` at row: 0; inspect its transcript")

func TestAnExportThatMetATableChangingUnderItIsTriedOnceMore(t *testing.T) {
	provider, report := runFlaky(t, tableChanged)
	if provider.calls != 2 {
		t.Fatalf("exported %d times, want a second attempt", provider.calls)
	}
	if strings.Contains(report.StagingError, "1412") || strings.Contains(report.StagingError, "twice") {
		t.Errorf("the second export passed and the job still carries the first one's failure: %q",
			report.StagingError)
	}
	if provider.dirs[0] == "" || provider.dirs[1] == "" {
		t.Errorf("an export was not given a directory: %q", provider.dirs)
	}
}

func TestAnExportThatFailsForAnotherReasonIsNotTriedAgain(t *testing.T) {
	provider, report := runFlaky(t, errors.New("cpanel: pkgacct failed: exit status 1: disk full"))
	if provider.calls != 1 {
		t.Fatalf("exported %d times; a full disk is not worth a second export", provider.calls)
	}
	if !strings.Contains(report.StagingError, "disk full") || strings.Contains(report.StagingError, "twice") {
		t.Errorf("the job does not carry the export's own failure: %q", report.StagingError)
	}
}

func TestAnExportThatFailsTwiceSaysBoth(t *testing.T) {
	again := errors.New("mysqldump: Error 1213: Deadlock found when trying to get lock")
	provider, report := runFlaky(t, tableChanged, again)
	if provider.calls != 2 {
		t.Fatalf("exported %d times, want exactly two", provider.calls)
	}
	for _, want := range []string{"failed twice", "Error 1412", "Error 1213"} {
		if !strings.Contains(report.StagingError, want) {
			t.Errorf("the job's failure does not say %q: %q", want, report.StagingError)
		}
	}
}
