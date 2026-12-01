package agent

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/shukiv/gniza/internal/pkgacct"
	"github.com/shukiv/gniza/internal/protocol"
)

// What staging found out is only on this machine's log until it is put on
// the report. A warning nobody reads is the same as no warning.
func TestWhatStagingFoundOutReachesTheReport(t *testing.T) {
	var report protocol.JobReport
	recordPayload(&report, pkgacct.Payload{
		Account:  "hayagold",
		Missing:  []pkgacct.Omission{{What: "database hayagold_wp", Why: "Lost connection (2013)"}},
		Warnings: []string{"12352 files are owned by another account, the first of them public_html/wp-config.php"},
	}, slog.New(slog.DiscardHandler))

	if len(report.Missing) != 1 || !strings.Contains(report.Missing[0], "2013") {
		t.Errorf("what the backup could not take is not on the report: %q", report.Missing)
	}
	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "public_html/wp-config.php") {
		t.Errorf("what the backup may not restore is not on the report: %q", report.Warnings)
	}
}

// A payload taken in a shape that deduplicates badly, or that cannot leave
// out what the schedule asked, is not a restore hazard and must not be
// reported as one. It still has to reach the report with its reason, so
// the operator can see it on the run rather than only on this machine.
func TestTheReasonAPayloadIsDegradedReachesTheReport(t *testing.T) {
	var report protocol.JobReport
	recordPayload(&report, pkgacct.Payload{
		Account:  "hayagold",
		Degraded: true,
		Reason:   "pkgacct on this server cannot exclude the home directory; metadata archive duplicates it",
	}, slog.New(slog.DiscardHandler))

	if !strings.Contains(report.Degraded, "duplicates it") {
		t.Errorf("why the backup is not as scheduled is not on the report: %q", report.Degraded)
	}
	if len(report.Warnings) != 0 {
		t.Errorf("a degraded payload is not a restore hazard but was reported as one: %q", report.Warnings)
	}
}

// A healthy payload says nothing about being degraded, so the report stays
// as it was for every run that was never degraded.
func TestAHealthyPayloadIsNotReportedDegraded(t *testing.T) {
	var report protocol.JobReport
	recordPayload(&report, pkgacct.Payload{Account: "hayagold"}, slog.New(slog.DiscardHandler))

	if report.Degraded != "" {
		t.Errorf("a payload that is as scheduled was reported degraded: %q", report.Degraded)
	}
}
