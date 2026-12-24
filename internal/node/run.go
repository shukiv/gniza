package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/shukiv/gniza/internal/cpanel"
	"github.com/shukiv/gniza/internal/destination"
	"github.com/shukiv/gniza/internal/granular"
	"github.com/shukiv/gniza/internal/human"
	"github.com/shukiv/gniza/internal/job"
	"github.com/shukiv/gniza/internal/nodestore"
	"github.com/shukiv/gniza/internal/notify"
	"github.com/shukiv/gniza/internal/panel"
	"github.com/shukiv/gniza/internal/protocol"
	"github.com/shukiv/gniza/internal/reassemble"
	"github.com/shukiv/gniza/internal/resticrun"
	"github.com/shukiv/gniza/internal/vault"
)

// EnsureProvisioned creates any repository that does not exist yet on its
// destination.
//
// The first repository is initialised normally; every later one copies its
// chunker parameters, because those are fixed at creation and cannot be
// changed afterwards. See docs/DESIGN.md §7.
func (e *Engine) EnsureProvisioned(ctx context.Context) (int, error) {
	repos, err := e.store.Repositories()
	if err != nil {
		return 0, err
	}

	var created int
	for _, repo := range repos {
		if repo.InitialisedAt != nil {
			continue
		}
		// Initialisation only creates repository data, which an append-only
		// endpoint permits. The delete-capable endpoint is deliberately not
		// used for normal source-server work.
		target, err := e.OpenRepository(repo.ID, false)
		if err != nil {
			return created, err
		}

		// Matching chunker parameters make copies between repositories
		// cheaper. They are not worth a destination that never gets a
		// repository: a source that was removed before this one was
		// created, or one that cannot be opened in the same restic
		// process, is let go of, and the repository is created on its
		// own. Seen on a live server: a destination added beside the old
		// one with a key of its own, "conflicting backend option
		// sftp.args" on every backup, and then the old destination
		// removed, "open chunker source: nodestore: not found" after it.
		var source *resticrun.Repository
		if repo.ChunkerSourceRepoID != "" {
			opened, err := e.OpenRepository(repo.ChunkerSourceRepoID, false)
			switch {
			case errors.Is(err, nodestore.ErrNotFound):
				e.log.Warn("the repository this one copies its chunker parameters from "+
					"has been removed, so it is created on its own",
					"repository_id", repo.ID, "chunker_source", repo.ChunkerSourceRepoID)
				repo, err = e.forgetChunkerSource(repo)
				if err != nil {
					return created, err
				}
			case err != nil:
				return created, fmt.Errorf("node: open chunker source: %w", err)
			default:
				source = &opened
			}
		}
		err = e.runner.Init(ctx, target, source)
		if source != nil && errors.Is(err, resticrun.ErrOptionConflict) {
			e.log.Warn("the repository this one copies its chunker parameters from "+
				"cannot be opened in the same restic process, so it is created on its own",
				"repository_id", repo.ID, "chunker_source", repo.ChunkerSourceRepoID,
				"error", err)
			if repo, err = e.forgetChunkerSource(repo); err != nil {
				return created, err
			}
			err = e.runner.Init(ctx, target, nil)
		}
		if err != nil {
			if repositoryAlreadyThere(err) {
				// The password for that repository was made a moment ago
				// and is not the one it was created with, so there is
				// nothing to do here but say so. Attaching it is a
				// different operation with a different question: what is
				// its password.
				return created, fmt.Errorf(
					"there is already a repository at %s. Gniza did not make it and "+
						"cannot read it with the password it made for this destination. "+
						"If those are this server's earlier backups, attach them under "+
						"Restore -> Disaster recovery, which asks for the password they "+
						"were made with. If they are not, give this destination a folder "+
						"of its own",
					repo.Path)
			}
			return created, err
		}
		if err := e.store.MarkRepositoryInitialised(repo.ID); err != nil {
			return created, err
		}
		e.log.Info("repository created",
			"repository_id", repo.ID, "path", repo.Path,
			"chunker_source", repo.ChunkerSourceRepoID)
		created++
	}
	return created, nil
}

// forgetChunkerSource records that the repository copies its chunker
// parameters from nothing, and returns it as stored.
func (e *Engine) forgetChunkerSource(repo nodestore.Repository) (nodestore.Repository, error) {
	repo.ChunkerSourceRepoID = ""
	stored, err := e.store.PutRepository(repo)
	if err != nil {
		return repo, fmt.Errorf("node: forget chunker source: %w", err)
	}
	return stored, nil
}

// repositoryAlreadyThere reports whether restic refused to create a
// repository because one is already at that path.
//
// restic says "create repository at ... failed: config file already
// exists" and exits 1, the same exit code it uses for everything else, so
// the sentence is what there is to go on.
func repositoryAlreadyThere(err error) bool {
	return err != nil && strings.Contains(err.Error(), "config file already exists")
}

// QueueBackup queues a backup of one account under a policy.
// QueueSystemBackup queues the server's own configuration, under the name
// it is stored as. It is queued like any account, so it goes to the same
// destinations, with the same retention and the same reporting.
func (e *Engine) QueueSystemBackup(policyID string) (nodestore.Job, error) {
	return e.QueueBackup(policyID, cpanel.SystemAccount)
}

func (e *Engine) QueueBackup(policyID, account string) (nodestore.Job, error) {
	e.workMu.Lock()
	defer e.workMu.Unlock()
	return e.queueBackup(policyID, account)
}

func (e *Engine) queueBackup(policyID, account string) (nodestore.Job, error) {
	running, err := e.store.RunningJobFor(account)
	if err != nil {
		return nodestore.Job{}, err
	}
	if running {
		// Two runs for one account would stage in the same directory.
		return nodestore.Job{}, fmt.Errorf("node: account %s already has work in flight", account)
	}
	return e.store.PutJob(nodestore.Job{
		PolicyID: policyID, Account: account, Status: job.StatusPending,
	})
}

// queueScheduled queues a schedule's run for an account it has come due
// for. Unlike QueueBackup it queues behind another schedule's run for the
// same account: an hourly database run and the nightly full one fell due
// together at 02:00, and the nightly was skipped every night with nothing
// but a log line to say so. Only a run of this same schedule that is
// still queued or going is reason to skip.
func (e *Engine) queueScheduled(policyID, account string) (nodestore.Job, error) {
	e.workMu.Lock()
	defer e.workMu.Unlock()
	queued, err := e.store.QueuedJobFor(account, policyID)
	if err != nil {
		return nodestore.Job{}, err
	}
	if queued {
		return nodestore.Job{}, fmt.Errorf("node: this schedule's last run for %s is still queued or going", account)
	}
	return e.store.PutJob(nodestore.Job{
		PolicyID: policyID, Account: account, Status: job.StatusPending,
	})
}

// QueueCoverageRepair re-runs an enabled policy that actually covers the
// account. It rejects stale or edited forms that name an unrelated policy.
func (e *Engine) QueueCoverageRepair(policyID, account string) (nodestore.Job, error) {
	policy, err := e.store.Policy(policyID)
	if err != nil {
		return nodestore.Job{}, err
	}
	if !policy.Enabled || len(policy.RepositoryIDs) == 0 {
		return nodestore.Job{}, errors.New("node: that schedule is not enabled with a destination")
	}
	covered := policy.AllAccounts()
	for _, selected := range policy.Accounts {
		if selected == account {
			covered = true
			break
		}
	}
	if !covered {
		return nodestore.Job{}, fmt.Errorf("node: schedule %q does not cover %s", policy.Name, account)
	}
	return e.QueueBackup(policy.ID, account)
}

// QueueRestore queues a restore.
func (e *Engine) QueueRestore(restore nodestore.Restore) (nodestore.Restore, error) {
	if restore.SnapshotID == "" {
		return nodestore.Restore{}, errors.New("node: restore needs a snapshot")
	}
	// Which account this belongs to, and not merely which name. What it
	// produces may sit on this server for days, and the name may be
	// somebody else's by then.
	if restore.AccountSince.IsZero() {
		restore.AccountSince = e.AccountSince(restore.Account)
	}
	if restore.Kind == "" {
		restore.Kind = protocol.RestoreAccount
	}
	e.workMu.Lock()
	defer e.workMu.Unlock()
	if restore.Kind == KindVerify {
		// A rehearsal keeps nothing and applies nothing, so the checks
		// that follow do not apply to it.
		running, err := e.store.RunningJobFor(restore.Account)
		if err != nil {
			return nodestore.Restore{}, err
		}
		if running {
			return nodestore.Restore{}, fmt.Errorf(
				"node: account %s already has work in flight", restore.Account)
		}
		return e.store.PutRestore(restore)
	}
	if restore.Kind == protocol.RestoreFiles && len(restore.IncludePaths) == 0 {
		return nodestore.Restore{}, errors.New("node: a files restore needs at least one path")
	}
	// Applying means writing into the live account. A whole account goes
	// through cPanel's own restore; a single part of one is written back
	// only for the parts that can be, which granular decides. Nothing else
	// may carry the flag: a request that reached here asking to apply a
	// zone file or the account's configuration is refused, not downgraded.
	if restore.Apply {
		switch restore.Kind {
		case protocol.RestoreAccount:
		case protocol.RestoreItems:
			// Every part of a basket, not merely the first. One item
			// that cannot be written back makes the whole request a
			// copy to download, because applying the rest and leaving
			// that one out is not what was asked for.
			for _, selection := range restore.Selections() {
				if !granular.Kind(selection.Kind).CanApply() {
					return nodestore.Restore{}, fmt.Errorf(
						"node: a %s restore cannot be written into the live account",
						selection.Kind)
				}
			}
		default:
			return nodestore.Restore{}, errors.New(
				"node: only a whole-account restore can be applied")
		}
	}

	running, err := e.store.RunningJobFor(restore.Account)
	if err != nil {
		return nodestore.Restore{}, err
	}
	if running {
		return nodestore.Restore{}, fmt.Errorf(
			"node: account %s already has work in flight", restore.Account)
	}
	return e.store.PutRestore(restore)
}

// RunOnce performs the oldest piece of pending work, if any, and reports
// whether it did anything.
func (e *Engine) RunOnce(ctx context.Context) (bool, error) {
	if e.checking.Load() {
		// A check holds the repository to itself. Work that is queued
		// stays queued until it is over; started now, it would fail on
		// the lock.
		return false, nil
	}
	restore, backup, err := e.store.PendingWork()
	if err != nil {
		return false, err
	}
	switch {
	case restore != nil:
		return true, e.runRestore(ctx, *restore)
	case backup != nil:
		return true, e.runBackup(ctx, *backup)
	default:
		return false, nil
	}
}

func (e *Engine) runBackup(ctx context.Context, stored nodestore.Job) error {
	// A destination whose repository was never created is not a
	// destination yet. It is created when one is added, but only on the
	// branch where the login was proved in the same request -- a host key
	// confirmed in a second step, or a login that came back with a
	// warning, left the destination saved and the repository missing, and
	// nothing made it again until the service restarted. Between those
	// two, every backup failed with restic's own words for it:
	//
	//	Fatal: repository does not exist: unable to open config file
	//
	// Making it here costs one store read on a run that has nothing to
	// create, and the alternative is a server that says it is backing up
	// and is not.
	e.log.Debug("backup starting",
		"job_id", stored.ID, "account", stored.Account, "policy_id", stored.PolicyID)
	if created, err := e.EnsureProvisioned(ctx); err != nil {
		e.log.Error("create a repository that is not there yet",
			"job_id", stored.ID, "account", stored.Account, "error", err)
	} else if created > 0 {
		e.log.Warn("created a repository that had not been created when its "+
			"destination was added", "count", created)
	}

	policy, err := e.store.Policy(stored.PolicyID)
	if err != nil {
		return e.failJob(stored, fmt.Sprintf("policy: %v", err))
	}
	var account panel.AccountInfo
	if stored.Account == cpanel.SystemAccount {
		// Not an account: cPanel has never heard of it, and the worker
		// knows to stage the server's configuration instead.
		account = panel.AccountInfo{User: cpanel.SystemAccount}
	} else {
		account, err = e.provider.Account(ctx, stored.Account)
		if err != nil {
			return e.failJob(stored, fmt.Sprintf("account: %v", err))
		}
		// Which unix account this name means, recorded as it is seen. A
		// name that has changed hands since the last backup is a
		// different customer, and this is where that is noticed.
		if _, err := e.noteIdentity(stored.Account); err != nil {
			e.log.Warn("record which account this name means",
				"account", stored.Account, "error", err)
		}
	}
	assignment, err := e.assignmentFor(stored, policy, account)
	if err != nil {
		return e.failJob(stored, err.Error())
	}
	stored.CompleteAccount = stored.Account != cpanel.SystemAccount &&
		!policy.SkipHomedir && !policy.SkipDatabases && !policy.SkipEmail
	stored.PolicyName = policy.Name

	now := time.Now().UTC()
	stored.Status = job.StatusRunning
	stored.StartedAt = &now
	if _, err := e.store.PutJob(stored); err != nil {
		return err
	}
	e.Notify(ctx, notify.Message{
		Event: notify.EventStarted, Account: stored.Account,
		Subject: fmt.Sprintf("Backing up %s", stored.Account),
		Body:    "The backup has started. Another message follows when it finishes.",
	})

	report := e.worker.RunJob(ctx, assignment)

	stored.StagingErr = report.StagingError
	stored.Missing = report.Missing
	stored.Warnings = report.Warnings
	stored.Degraded = report.Degraded
	stored.Staged = nil
	if report.Staged != nil {
		stored.Staged = &nodestore.JobStaged{
			Mode: report.Staged.Mode, Parts: report.Staged.Parts, Paths: report.Staged.Paths,
			Databases: report.Staged.Databases, Skipped: report.Staged.Skipped,
		}
	}
	if len(report.Missing) > 0 {
		// Something the account has is not in this backup. It is worth
		// keeping and worth reporting, but it cannot authorise deleting
		// the account it is a backup of.
		stored.CompleteAccount = false
	}
	stored.Targets = nil
	results := make([]job.TargetResult, 0, len(report.Targets))
	for _, target := range report.Targets {
		stored.Targets = append(stored.Targets, nodestore.JobTarget{
			RepositoryID:   target.RepositoryID,
			Status:         job.TargetStatus(target.Status),
			SnapshotID:     target.SnapshotID,
			BytesAdded:     target.BytesAdded,
			BytesProcessed: target.BytesProcessed,
			FilesNew:       target.FilesNew, FilesChanged: target.FilesChanged,
			FilesUnmodified: target.FilesUnmodified, FilesTotal: target.FilesTotal,
			DurationSecs: target.DurationSecs,
			Incomplete:   target.Incomplete,
			Error:        target.Error,
			Detail:       target.Detail,
		})
		results = append(results, job.TargetResult{Status: job.TargetStatus(target.Status), Incomplete: target.Incomplete})
	}
	if report.StagingError != "" {
		// Nothing was uploaded, so no target holds a copy.
		for i := range stored.Targets {
			stored.Targets[i].Status = job.TargetFailed
			stored.Targets[i].Error = report.StagingError
		}
		results = nil
		for _, repositoryID := range policy.RepositoryIDs {
			_ = repositoryID
			results = append(results, job.TargetResult{Status: job.TargetFailed})
		}
	}

	stored.Status = job.Rollup(results)
	// A percentage on a finished job says nothing, and "100%" beside a
	// failure would be a lie.
	stored.Progress = nil
	e.forgetProgress(stored.ID)
	finished := time.Now().UTC()
	stored.FinishedAt = &finished
	if _, err := e.store.PutJob(stored); err != nil {
		return err
	}
	e.log.Info("backup finished",
		"job_id", stored.ID, "account", stored.Account, "status", stored.Status)
	for _, target := range stored.Targets {
		e.log.Debug("backup copy",
			"job_id", stored.ID, "account", stored.Account,
			"repository_id", target.RepositoryID, "status", target.Status,
			"snapshot", target.SnapshotID, "read", target.BytesProcessed,
			"stored", target.BytesAdded, "seconds", target.DurationSecs,
			"error", target.Error)
	}
	e.notifyBackup(ctx, stored)
	return nil
}

// notifyBackup says what a finished backup came to, for whoever asked to
// be told. A backup that fails silently is the same as no backup.
func (e *Engine) notifyBackup(ctx context.Context, stored nodestore.Job) {
	message, send := backupMessage(stored)
	if !send {
		return
	}
	message.Body = backupDetail(stored, e.destinationNames())
	e.Notify(ctx, message)
}

// backupMessage is what a finished run is announced as, without the body,
// which needs the engine to name destinations.
//
// A run that stored everything it was asked for and a run that could not
// take one of the account's databases are both successes as far as the
// targets go, and they must not read the same. The second is announced as
// what it is, every time it happens: nobody goes looking in a job detail
// for a hole they were never told about.
func backupMessage(stored nodestore.Job) (notify.Message, bool) {
	message := notify.Message{Account: stored.Account}
	switch stored.Status {
	case job.StatusSuccess:
		message.Event = notify.EventBackupSucceeded
		message.Subject = fmt.Sprintf("Backed up %s", stored.Account)
	case job.StatusPartialSuccess:
		message.Event = notify.EventBackupPartial
		message.Subject = fmt.Sprintf("Backed up %s, with files it could not read", stored.Account)
	case job.StatusFailed:
		message.Event = notify.EventBackupFailed
		message.Subject = fmt.Sprintf("The backup of %s failed", stored.Account)
	default:
		return notify.Message{}, false
	}
	if len(stored.Missing) > 0 && stored.Status != job.StatusFailed {
		message.Event = notify.EventBackupPartial
		message.Subject = fmt.Sprintf("Backed up %s, without %s",
			stored.Account, countedThings(len(stored.Missing)))
	}
	return message, true
}

// countedThings names how much a backup is short by, for a subject line.
func countedThings(n int) string {
	if n == 1 {
		return "one thing it could not take"
	}
	return fmt.Sprintf("%d things it could not take", n)
}

// destinationNames maps each repository to the destination an operator
// named it, so a message says "Backup server" rather than the first eight
// characters of an identifier nobody has seen before.
func (e *Engine) destinationNames() map[string]string {
	names := map[string]string{}
	destinations, err := e.store.Destinations()
	if err != nil {
		e.log.Error("read destinations", "error", err)
		return names
	}
	byID := map[string]string{}
	for _, dest := range destinations {
		byID[dest.ID] = dest.Name
	}
	repos, err := e.store.Repositories()
	if err != nil {
		e.log.Error("read repositories", "error", err)
		return names
	}
	for _, repo := range repos {
		names[repo.ID] = byID[repo.DestinationID]
	}
	return names
}

// backupDetail is what the message says under its first line: what went
// wrong, or what it cost — per destination, because a backup that reached
// one of two is a different situation from one that reached both.
func backupDetail(stored nodestore.Job, names map[string]string) string {
	if stored.StagingErr != "" {
		return stored.StagingErr
	}
	var lines []string
	// First, because it is the part somebody has to act on. Everything
	// below it is about where the backup went, which is routine.
	for _, missing := range stored.Missing {
		lines = append(lines, "Not in this backup -- "+missing)
	}
	// Second, because it is about the restore rather than the backup:
	// everything is here, and it may not all go back.
	for _, warning := range stored.Warnings {
		lines = append(lines, "May not restore in full -- "+warning)
	}
	if stored.Degraded != "" {
		lines = append(lines, "Not quite as scheduled -- "+stored.Degraded)
	}
	for _, target := range stored.Targets {
		where := names[target.RepositoryID]
		if where == "" {
			where = short(target.RepositoryID)
		}
		switch {
		case target.Error != "":
			lines = append(lines, fmt.Sprintf("%s: %s", where, target.Error))
		case target.Incomplete:
			lines = append(lines, fmt.Sprintf(
				"%s: stored, but some files could not be read", where))
		default:
			lines = append(lines, fmt.Sprintf("%s: %s stored, out of %s read",
				where, human.Bytes(target.BytesAdded), human.Bytes(target.BytesProcessed)))
		}
	}
	if stored.StartedAt != nil && stored.FinishedAt != nil {
		lines = append(lines, fmt.Sprintf("It took %s.",
			roughly(stored.FinishedAt.Sub(*stored.StartedAt))))
	}
	return strings.Join(lines, "\n")
}

// short is an id an operator can recognise without being a whole line.
func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (e *Engine) failJob(stored nodestore.Job, reason string) error {
	stored.Status = job.StatusFailed
	stored.Progress = nil
	e.forgetProgress(stored.ID)
	stored.StagingErr = reason
	finished := time.Now().UTC()
	stored.FinishedAt = &finished
	e.log.Error("backup failed before starting",
		"job_id", stored.ID, "account", stored.Account, "error", reason)
	_, err := e.store.PutJob(stored)
	return err
}

func (e *Engine) runRestore(ctx context.Context, stored nodestore.Restore) error {
	if stored.Kind == KindVerify {
		return e.runDrill(ctx, stored)
	}
	// Asked for by one account, run for whoever holds the name now: a
	// restore queued before the account was removed and recreated is not
	// this customer's, and neither would be what it produced.
	if !e.BelongsToCurrentHolder(stored) {
		return e.failRestore(stored,
			"the account was removed and made again after this was asked for; "+
				"nothing was restored")
	}

	target, err := e.targetFor(stored.RepositoryID)
	if err != nil {
		return e.failRestore(stored, err.Error())
	}
	var account panel.AccountInfo
	if stored.Account == cpanel.SystemAccount {
		// The server's own settings are not an account, and asking cPanel
		// about them fails on the name alone.
		account = panel.AccountInfo{User: cpanel.SystemAccount}
	} else if found, lookupErr := e.provider.Account(ctx, stored.Account); lookupErr == nil {
		account = found
	} else {
		// An account that is not on this server is the case this whole
		// program exists for: the machine was lost and is being rebuilt.
		// Refusing to restore one because it is not already here made
		// recovery impossible on the only server that ever needs it.
		//
		// The lookup gives the size estimate and nothing else, so
		// without it the restore proceeds and the estimate is whatever
		// the snapshot turns out to hold.
		e.log.Info("restoring an account this server does not have",
			"account", stored.Account, "detail", lookupErr)
		account = panel.AccountInfo{User: stored.Account}
	}

	// The live account is not an estimate of a historical backup. It may
	// have been deleted, emptied after an incident, grown smaller since
	// the requested snapshot, or be holding what the backup leaves out.
	// Size the root-owned restore workspace from the snapshot, and fail
	// before writing if it cannot even be identified as this account's
	// backup.
	wholeAccountApply := stored.Apply && (stored.Kind == protocol.RestoreAccount || stored.Kind == "")
	snapshotBytes, err := e.snapshotBytes(ctx, stored.RepositoryID, stored.Account, stored.SnapshotID, wholeAccountApply)
	if err != nil {
		return e.failRestore(stored, err.Error())
	}
	itemBytes := e.itemBytes(ctx, stored)
	account.SizeBytes = restoreStagingEstimate(stored.Kind, snapshotBytes, itemBytes)

	now := time.Now().UTC()
	stored.Status = job.StatusRunning
	stored.StartedAt = &now
	if _, err := e.store.PutRestore(stored); err != nil {
		return err
	}
	doing := "The restore has started"
	if stored.Apply {
		// The one that replaces live data. An operator who did not
		// expect this message is the person who most needs it.
		doing = "A restore that writes into the live account has started"
	}
	e.Notify(ctx, notify.Message{
		Event: notify.EventStarted, Account: stored.Account,
		Subject: fmt.Sprintf("Restoring %s", stored.Account),
		Body:    doing + ". Another message follows when it finishes.",
	})

	report := e.worker.RunRestore(ctx, protocol.RestoreAssignment{
		JobID:        stored.ID,
		AccountID:    stored.Account,
		CPanelUser:   stored.Account,
		SnapshotID:   stored.SnapshotID,
		Kind:         stored.Kind,
		IncludePaths: stored.IncludePaths,
		TargetDir:    stored.TargetDir,
		ItemKind:     stored.ItemKind,
		ItemNames:    stored.ItemNames,
		Items:        restoreSelections(stored),
		Apply:        stored.Apply,
		Unrestricted: stored.Unrestricted,
		Source:       target,
		SizeEstimate: account.SizeBytes,
		ItemBytes:    itemBytes,
	})

	stored.Status = job.Status(report.Status)
	// A finished restore carries no progress. A stage and a percentage
	// beside it would read as one still running.
	stored.Progress = nil
	e.forgetProgress(stored.ID)
	stored.BytesRestored = report.BytesRestored
	stored.ArchivePath = report.ArchivePath
	stored.RestoredTo = report.RestoredTo
	if report.Detail != "" {
		stored.Detail = report.Detail
	}
	stored.Hint = report.Hint
	stored.Applied = report.Applied
	stored.Error = report.Error
	e.deliverToHome(ctx, &stored)
	finished := time.Now().UTC()
	stored.FinishedAt = &finished
	if _, err := e.store.PutRestore(stored); err != nil {
		return err
	}
	e.log.Info("restore finished",
		"restore_id", stored.ID, "account", stored.Account, "status", stored.Status)
	subject := fmt.Sprintf("Restored %s", stored.Account)
	if stored.Status == job.StatusFailed {
		subject = fmt.Sprintf("The restore of %s failed", stored.Account)
	}
	body := stored.Detail
	if stored.Error != "" {
		body = stored.Error
	}
	e.Notify(ctx, notify.Message{
		Event: notify.EventRestore, Account: stored.Account,
		Subject: subject, Body: body,
	})
	return nil
}

// snapshotBytes returns the amount of source data restic recorded for one
// account snapshot. A short snapshot id is accepted because the restore
// path accepts it too.
func (e *Engine) snapshotBytes(ctx context.Context, repositoryID, account, snapshotID string, requireComplete bool) (uint64, error) {
	snapshots, err := e.Snapshots(ctx, repositoryID, account)
	if err != nil {
		return 0, err
	}
	for _, snapshot := range snapshots {
		if snapshot.ID == snapshotID || snapshot.ShortID == snapshotID {
			if snapshot.Account() != account {
				break
			}
			if requireComplete && !snapshot.Complete() {
				return 0, fmt.Errorf("node: refusing to apply an incomplete account backup: %s", strings.Join(snapshot.Skipped(), ", "))
			}
			repo, err := e.OpenRepository(repositoryID, false)
			if err != nil {
				return 0, err
			}
			return e.runner.RestoreSize(ctx, repo, snapshot)
		}
	}
	return 0, fmt.Errorf("node: snapshot %s does not belong to %s", snapshotID, account)
}

// itemBytes is what the parts of an account this restore asks for come
// to, according to the backup itself. Zero when the backup cannot be
// asked, which is not an error: the caller then keeps the whole-account
// figure, which is always enough.
func (e *Engine) itemBytes(ctx context.Context, stored nodestore.Restore) uint64 {
	switch stored.Kind {
	case protocol.RestoreItems:
	case protocol.RestoreFiles:
		// Named files out of a backup, which is the other restore that
		// takes a small part of a large account.
		return e.pathBytes(ctx, stored, stored.IncludePaths)
	default:
		return 0
	}
	selections := restoreSelections(stored)
	if len(selections) == 0 && stored.ItemKind != "" {
		selections = []protocol.RestoreSelection{{Kind: stored.ItemKind, Names: stored.ItemNames}}
	}
	if len(selections) == 0 {
		return 0
	}
	snapshots, err := e.Snapshots(ctx, stored.RepositoryID, stored.Account)
	if err != nil {
		return 0
	}
	var snapshot resticrun.Snapshot
	for _, candidate := range snapshots {
		if candidate.ID == stored.SnapshotID {
			snapshot = candidate
			break
		}
	}
	if snapshot.ID == "" {
		return 0
	}
	parts, err := reassemble.Classify(snapshot.Paths)
	if err != nil {
		return 0
	}
	requests := make([]granular.Request, 0, len(selections))
	for _, selection := range selections {
		requests = append(requests, granular.Request{
			Kind: granular.Kind(selection.Kind), Account: stored.Account, Names: selection.Names,
		})
	}
	plan, err := granular.BuildAll(e.provider.Layout(), parts, requests)
	if err != nil || len(plan.Include) == 0 {
		return 0
	}
	return e.pathBytes(ctx, stored, plan.Include)
}

// pathBytes asks the backup what these paths come to.
func (e *Engine) pathBytes(ctx context.Context, stored nodestore.Restore, paths []string) uint64 {
	if len(paths) == 0 {
		return 0
	}
	repo, err := e.OpenRepository(stored.RepositoryID, false)
	if err != nil {
		return 0
	}
	entries, err := e.runner.Ls(ctx, repo, stored.SnapshotID, paths...)
	if err != nil {
		// A listing too large to take at once, or a backend that would
		// not answer. Either way the account's own figure stands.
		e.log.Debug("could not size what is being restored",
			"account", stored.Account, "error", errorText(err))
		return 0
	}
	return sizeOfEntries(entries)
}

// sizeOfEntries is what a listing comes to, and zero when it cannot be
// known from the listing alone.
//
// "restic ls" without --recursive lists a directory's direct children, so
// a directory in the answer means there is more underneath that was not
// counted. Summing anyway would size a 30 GiB folder from the few
// kilobytes of files at its top and hand the restore scratch space it
// cannot possibly fit in -- filling a volume on a live cPanel server,
// which is worse than the over-refusal this replaces. So any directory
// means the account's own figure stands.
func sizeOfEntries(entries []resticrun.Entry) uint64 {
	var total uint64
	for _, entry := range entries {
		if entry.IsDir() {
			return 0
		}
		total += entry.Size
	}
	return total
}

// restoreStagingEstimate is the scratch space this restore needs at its
// fullest, which depends on what it is going to write.
//
// A whole-account restore writes the account tree and then a second copy
// of it: either the tar it repacks, or the copy restorepkg makes beside
// whatever it is handed. Two copies of the backup -- not of the account
// that is on the disk now, which the backup left part of on purpose. On
// the validation host a 24.4 GiB account with 12 GiB of application
// backups and 1.3 GiB of trash in it made a 7.1 GiB backup, and putting
// it back was refused for wanting 49.9 GiB of scratch on a disk with
// 21.9 GiB free.
//
// A restore of one item writes that item. Sizing it as a whole account
// made taking one 800 KiB database out of a 48.7 GiB account ask for
// 176.5 GiB, which no server that account lives on is going to have --
// so the feature was unusable on exactly the accounts that need it.
// itemBytes is what the backup says those items come to; zero means the
// backup could not be asked, and then the account's own figure stands
// rather than a guess that would fill the volume.
func restoreStagingEstimate(kind string, snapshotBytes, itemBytes uint64) uint64 {
	if snapshotBytes == 0 {
		return 0
	}
	switch kind {
	case protocol.RestoreItems, protocol.RestoreFiles:
		if itemBytes > 0 {
			return reassemble.ArchiveBytes(itemBytes)
		}
	}
	return reassemble.ArchiveBytes(snapshotBytes)
}

// runDrill rehearses a restore and records what it proved.
func (e *Engine) runDrill(ctx context.Context, stored nodestore.Restore) error {
	now := time.Now().UTC()
	stored.Status = job.StatusRunning
	stored.StartedAt = &now
	if _, err := e.store.PutRestore(stored); err != nil {
		return err
	}

	checks, skipped, err := e.drill(ctx, stored.RepositoryID, stored.Account, stored.Scheduled)
	finished := time.Now().UTC()
	stored.FinishedAt = &finished
	// A rehearsal of a backup taken without part of the account proves
	// what that backup holds and nothing about the rest. Recorded so the
	// page can say so rather than show the same tick a whole account gets.
	stored.SkippedParts = skipped
	stored.PartialSource = len(skipped) > 0
	if err != nil && stored.Scheduled && notRehearsed(err) {
		// The server asked for it and the server could not spare what it
		// takes. That is written down as what it is: the backup was not
		// found wanting, it was not looked at.
		stored.Kind = KindNotRehearsed
		stored.Status = job.StatusCancelled
		stored.Error = err.Error()
		e.log.Warn("a scheduled rehearsal was not run",
			"account", stored.Account, "reason", err)
	} else if err != nil {
		stored.Status = job.StatusFailed
		stored.Error = err.Error()
		if len(checks) > 0 {
			stored.Detail = "passed before failing: " + strings.Join(checks, "; ")
		}
		e.log.Error("restore rehearsal failed",
			"account", stored.Account, "error", err, "checks", checks)
		e.tellOfFailedRehearsal(ctx, stored, err)
	} else {
		stored.Status = job.StatusSuccess
		stored.Detail = strings.Join(checks, "; ")
		e.log.Info("restore rehearsal passed",
			"account", stored.Account, "checks", checks)
	}
	_, storeErr := e.store.PutRestore(stored)
	return storeErr
}

func (e *Engine) failRestore(stored nodestore.Restore, reason string) error {
	stored.Status = job.StatusFailed
	stored.Error = reason
	finished := time.Now().UTC()
	stored.FinishedAt = &finished
	e.log.Error("restore failed before starting", "restore_id", stored.ID, "error", reason)
	_, err := e.store.PutRestore(stored)
	return err
}

// Schedule queues whatever the policies say is due.
//
// A policy that has never run, or has been dormant longer than the catch-up
// window, starts from the edge of that window: a server that was off for a
// week should run tonight's backup, not seven of them.
func (e *Engine) Schedule(ctx context.Context, now time.Time) (int, error) {
	// Cheap — one readdir and a stat per finished output — and it is the
	// only thing that runs regularly on a server that is never restarted.
	if err := e.SweepWorkdir(); err != nil {
		e.log.Error("sweep the work directory", "error", err)
	}
	e.watchForTrouble(ctx, now)
	// Outside watchForTrouble, which returns early when nothing is
	// listening: how full a destination is has to be on the page whether
	// or not anybody has set up somewhere to be told about it.
	e.upkeep(ctx, now)
	e.rehearseAccounts(ctx, now)
	e.sweepDeletedAccounts(ctx, now)
	e.checkForUpdate(ctx, now)
	e.sweepPreparedKeys(now)
	if now.Sub(e.lastReconcile) >= time.Minute {
		if err := e.ReconcileAccounts(ctx); err != nil {
			e.log.Warn("reconcile cPanel accounts", "error", err)
		} else {
			e.lastReconcile = now
		}
	}

	policies, err := e.store.Policies()
	if err != nil {
		return 0, err
	}

	// The policies are looked at between runs only, so a firing that came
	// while the queue was draining -- a 02:30 schedule behind a nightly
	// run that went on until 04:45 -- was never seen, and by the next look
	// it was older than the window and dropped. The look reaches back to
	// the last one, once; after a restart the window alone bounds it.
	earliest := now.Add(-catchUpWindow)
	if !e.lastScheduled.IsZero() && e.lastScheduled.Before(earliest) {
		earliest = e.lastScheduled
	}

	var queued int
	for _, policy := range policies {
		if !policy.Enabled || len(policy.RepositoryIDs) == 0 {
			// Said at debug rather than not at all: "why did nothing run
			// last night" is answered by a schedule that is switched off
			// or has no destination, and neither is visible from a log
			// that only records what did happen.
			e.log.Debug("schedule skipped",
				"policy", policy.Name, "enabled", policy.Enabled,
				"destinations", len(policy.RepositoryIDs))
			continue
		}
		schedule, err := cron.ParseStandard(policy.ScheduleCron)
		if err != nil {
			e.log.Error("policy schedule is not valid",
				"policy", policy.Name, "cron", policy.ScheduleCron, "error", err)
			continue
		}

		last := time.Time{}
		if policy.LastRunAt != nil {
			last = *policy.LastRunAt
		}
		if next := nextFiring(schedule, last, earliest, now.Location()); next.After(now) {
			e.log.Debug("schedule is not due",
				"policy", policy.Name, "cron", policy.ScheduleCron,
				"due", next.UTC().Format(time.RFC3339))
			continue
		}

		accounts, err := e.accountsFor(ctx, policy)
		if err != nil {
			e.log.Error("resolve policy accounts", "policy", policy.Name, "error", err)
			continue
		}
		// The names, not a count: "why did this account not run last
		// night" is answered by whether the schedule resolved to it.
		e.log.Debug("schedule is due",
			"policy", policy.Name, "cron", policy.ScheduleCron,
			"accounts", strings.Join(accounts, ","),
			"include_system", policy.IncludeSystem,
			"destinations", len(policy.RepositoryIDs))
		e.preTasks(ctx, now)
		if err := e.store.SetPolicyLastRun(policy.ID, now); err != nil {
			return queued, err
		}
		if policy.IncludeSystem {
			// The server's own configuration goes first: it is small, and
			// a replacement machine needs it before the accounts on it
			// mean anything.
			accounts = append([]string{cpanel.SystemAccount}, accounts...)
		}
		for _, account := range accounts {
			if _, err := e.queueScheduled(policy.ID, account); err != nil {
				// This schedule's previous run for the account is still
				// going, which is a skip rather than a failure.
				e.log.Warn("skipped account", "policy", policy.Name,
					"account", account, "reason", err)
				continue
			}
			queued++
		}
		if queued > 0 {
			e.backupsFired.Store(true)
		}
		e.log.Info("policy fired", "policy", policy.Name, "queued", queued)
	}
	e.lastScheduled = now
	return queued, nil
}

// catchUpWindow bounds how far back a restart looks for missed schedules.
const catchUpWindow = 2 * time.Hour

// nextFiring is when a schedule next comes due after last, on the server's
// clock, looking no further back than earliest: a policy that has never run,
// or has been dormant longer than the catch-up window, starts from the edge of
// that window.
//
// A cron line has no zone and is read in the zone of the time it is handed,
// and a last firing comes back from the store in UTC. Read there, "0 2 * * *"
// also comes due at 02:00 UTC, which ran every backup twice a night on a
// server one or two hours ahead of it.
//
// The hour the clocks go back happens twice, and a schedule in it would fire
// in both. The second time is not a new night, so a firing no later on the
// wall than the last one is passed over. A schedule that runs every few
// minutes waits out that hour rather than running through it.
func nextFiring(schedule cron.Schedule, last, earliest time.Time, server *time.Location) time.Time {
	from := last
	if from.Before(earliest) {
		from = earliest
	}
	next := schedule.Next(from.In(server))
	// Compared with the firing itself, not with where the search started:
	// the edge of the window moves on and would let the repeat through.
	lastOnTheWall := onTheWall(last.In(server))
	// Next answers with the zero time for a date that never comes.
	for !next.IsZero() && !onTheWall(next).After(lastOnTheWall) {
		next = schedule.Next(next)
	}
	return next
}

// onTheWall is what a clock on the wall would show, as a time that can be
// compared across a change of offset.
func onTheWall(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

// watchForTrouble raises the two things no run reports, because no run
// happens: an account whose backups have stopped, and a run that started
// and never finished. Each is said once, when it becomes true.
func (e *Engine) watchForTrouble(ctx context.Context, now time.Time) {
	// The scheduler ticks every 15 seconds; nothing here changes that
	// fast, and accountsFor reads the account registry per policy.
	e.alertedMu.Lock()
	if now.Sub(e.lastWatch) < watchEvery {
		e.alertedMu.Unlock()
		return
	}
	e.lastWatch = now
	e.alertedMu.Unlock()

	// Nothing is listening yet. Say nothing rather than marking every
	// current problem as already told, which would leave the operator's
	// first channel silent about the very thing they added it for.
	channels, err := e.store.Channels()
	if err != nil {
		e.log.Error("read notification channels", "error", err)
		return
	}
	listening := false
	for _, channel := range channels {
		if channel.Enabled {
			listening = true
			break
		}
	}
	if !listening {
		return
	}

	jobs, err := e.store.Jobs(0)
	if err != nil {
		e.log.Error("read jobs", "error", err)
		return
	}
	policies, err := e.store.Policies()
	if err != nil {
		e.log.Error("read policies", "error", err)
		return
	}

	stuckAfter := 6 * time.Hour
	for _, policy := range policies {
		if policy.AlertRunHours > 0 {
			if asked := time.Duration(policy.AlertRunHours) * time.Hour; asked < stuckAfter {
				stuckAfter = asked
			}
		}
	}

	e.alertedMu.Lock()
	defer e.alertedMu.Unlock()
	if e.alerted == nil {
		e.alerted = map[string]bool{}
	}

	for _, stored := range jobs {
		if stored.Status.Terminal() || stored.StartedAt == nil {
			continue
		}
		key := "stuck:" + stored.ID
		if now.Sub(*stored.StartedAt) < stuckAfter || e.alerted[key] {
			continue
		}
		e.alerted[key] = true
		e.Notify(ctx, notify.Message{
			Event:   notify.EventStuck,
			Account: stored.Account,
			Subject: fmt.Sprintf("The backup of %s has been running for %s",
				stored.Account, roughly(now.Sub(*stored.StartedAt))),
			Body: "A run that long is usually stuck rather than slow. It is holding the " +
				"staging space and the queue behind it.",
		})
	}

	// An account is overdue when its own schedule has come and gone
	// without a good backup, twice over.
	latest := map[string]nodestore.Job{}
	for _, stored := range jobs {
		if stored.Status != job.StatusSuccess {
			continue
		}
		if previous, seen := latest[stored.Account]; !seen || stored.QueuedAt.After(previous.QueuedAt) {
			latest[stored.Account] = stored
		}
	}
	for _, policy := range policies {
		if !policy.Enabled || len(policy.RepositoryIDs) == 0 {
			continue
		}
		schedule, err := cron.ParseStandard(policy.ScheduleCron)
		if err != nil {
			continue
		}
		if policy.AlertNoBackupDays < 0 {
			// The operator said never for this schedule.
			continue
		}
		first := schedule.Next(now)
		overdue := 2 * schedule.Next(first).Sub(first)
		if policy.AlertNoBackupDays > 0 {
			overdue = time.Duration(policy.AlertNoBackupDays) * 24 * time.Hour
		}
		if overdue <= 0 {
			continue
		}

		accounts, err := e.accountsFor(ctx, policy)
		if err != nil {
			continue
		}
		for _, account := range accounts {
			last, backedUp := latest[account]
			if backedUp && now.Sub(last.QueuedAt) < overdue {
				delete(e.alerted, "overdue:"+account)
				continue
			}
			key := "overdue:" + account
			if e.alerted[key] {
				continue
			}
			e.alerted[key] = true
			body := fmt.Sprintf("Nothing has backed it up in the last %s, and %q says it should have.",
				roughly(overdue), policy.Name)
			if !backedUp {
				body = fmt.Sprintf("It has never been backed up successfully, and %q says it should have been.",
					policy.Name)
			}
			e.Notify(ctx, notify.Message{
				Event:   notify.EventOverdue,
				Account: account,
				Subject: fmt.Sprintf("%s has no recent backup", account),
				Body:    body,
			})
		}
	}
}

// probeDestinations reaches each destination that has not been reached
// lately, so that one which went away is reported and how much room is left
// on it stays on the page. How long ago is read from the store, so a restart
// does not log in to every destination again.
func (e *Engine) probeDestinations(ctx context.Context, now time.Time) {
	destinations, err := e.store.Destinations()
	if err != nil {
		e.log.Error("read destinations", "error", err)
		return
	}
	for _, dest := range destinations {
		if dest.LastCheckedAt != nil && now.Sub(*dest.LastCheckedAt) < probeEvery {
			continue
		}
		// TestDestination records the result and says so if it changed.
		// A probe that succeeded says nothing above debug on purpose: a
		// log of things that are fine is a log nobody reads. At debug it
		// is how an operator sees the probe is running at all.
		started := time.Now()
		err := e.TestDestination(ctx, dest.ID)
		e.log.Debug("probed a destination", "destination", dest.Name,
			"kind", dest.Type, "took", time.Since(started).Round(time.Millisecond).String(),
			"error", errorText(err))
		if err != nil {
			e.log.Warn("destination unreachable", "destination", dest.Name, "error", err)
		}
	}
}

// roughly says a duration the way a person would, for a sentence rather
// than a table.
func roughly(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
}

func (e *Engine) accountsFor(ctx context.Context, policy nodestore.Policy) ([]string, error) {
	if !policy.AllAccounts() {
		return policy.Accounts, nil
	}
	// Resolved at run time, so accounts created since the policy was
	// written are backed up without anyone remembering to edit it.
	accounts, err := e.provider.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(accounts))
	for _, account := range accounts {
		names = append(names, account.User)
	}
	return names, nil
}

// Run drives the scheduler and the worker until the context is cancelled.
func (e *Engine) Run(ctx context.Context) error {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	// The loop below is inside a run for as long as the run lasts, and the
	// alert for a run that has stopped moving is about exactly that run,
	// so it cannot wait for the loop. It is looked at on its own clock;
	// watchForTrouble keeps its own lock and its own pace.
	go func() {
		watch := time.NewTicker(watchEvery)
		defer watch.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-watch.C:
				e.watchForTrouble(ctx, now)
			}
		}
	}()

	for {
		if _, err := e.Schedule(ctx, time.Now()); err != nil {
			e.log.Error("scheduler", "error", err)
		}
		// Drain the queue before sleeping, so a policy that queued ten
		// accounts does not take ten ticks to start the second one.
		for {
			did, err := e.RunOnce(ctx)
			if err != nil {
				e.log.Error("run work", "error", err)
				break
			}
			if !did {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Forget applies a policy's retention to a repository and prunes.
//
// In fleet mode this runs on a separate trusted host. Standalone has no
// such host, so it runs here — which means the credential that can delete
// backups lives on the machine an attacker would compromise. That is the
// trade standalone makes; see docs/adr/0007-standalone-mode.md.
func (e *Engine) Forget(ctx context.Context, repositoryID string, retention nodestore.Retention, prune bool) error {
	repo, err := e.OpenRepository(repositoryID, true)
	if err != nil {
		return err
	}
	incomplete, err := e.incompleteSnapshots(repositoryID)
	if err != nil {
		return err
	}
	return e.runner.Forget(ctx, repo, resticrun.ForgetSpec{
		ProtectedSnapshotIDs: incomplete,
		KeepLast:             retention.KeepLast,
		KeepDaily:            retention.KeepDaily,
		KeepWeekly:           retention.KeepWeekly,
		KeepMonthly:          retention.KeepMonthly,
		KeepYearly:           retention.KeepYearly,
		// A repository holds every account on this server, so retention is
		// per account, and snapshot tags are what identify an account.
		GroupBy: "host,tags",
		Prune:   prune,
	})
}

// Check verifies a repository's integrity.
func (e *Engine) Check(ctx context.Context, repositoryID string, readDataSubsetPercent int) error {
	repo, err := e.OpenRepository(repositoryID, false)
	if err != nil {
		return err
	}
	return e.runner.Check(ctx, repo, resticrun.CheckSpec{
		ReadDataSubsetPercent: readDataSubsetPercent,
	})
}

// Drill rehearses a restore into scratch space and throws the result away.
//
// It never applies anything: the live account is not touched, and nothing
// is kept. What it answers is whether the backup can be turned back into an
// account at all, which is the only question worth asking of a backup
// nightly.
//
// Scratch space is allocated through the staging manager so the same disk
// check that guards a backup guards this too. A rehearsal that filled the
// volume would be worse than no rehearsal.
func (e *Engine) Drill(ctx context.Context, repositoryID, account string) (
	checks []string, skipped []string, err error) {
	return e.drill(ctx, repositoryID, account, false)
}

// drill is Drill, for a rehearsal somebody asked for or one the schedule
// did. The second is held to less of the disk.
func (e *Engine) drill(ctx context.Context, repositoryID, account string, scheduled bool) (
	checks []string, skipped []string, err error) {
	repo, err := e.OpenRepository(repositoryID, false)
	if err != nil {
		return nil, nil, err
	}
	snapshots, err := e.Snapshots(ctx, repositoryID, account)
	if err != nil {
		return nil, nil, err
	}
	// The same choice a recovery would make, or the rehearsal answers a
	// question about a snapshot nobody would restore. A partial backup is
	// still rehearsed when it is all there is -- what it does not hold is
	// then part of the answer rather than a silent pass.
	newest, partial, _ := newestForRecovery(snapshots, account, time.Time{})
	if newest.ID == "" {
		newest = partial
	}
	if newest.ID == "" {
		return nil, nil, fmt.Errorf("node: no backup of %s to rehearse", account)
	}
	for _, part := range newest.Skipped() {
		if part == "unverified source reads" {
			return nil, newest.Skipped(), fmt.Errorf("node: the backup's source reads are unverified; a rehearsal cannot certify it as complete")
		}
	}

	sourceBytes, err := e.runner.RestoreSize(ctx, repo, newest)
	if err != nil {
		return nil, nil, err
	}
	// A rehearsal stops at the tree, so it needs room for one copy of the
	// account rather than two. Asking for two is what stopped a 48.7 GiB
	// account being rehearsed on a server with 63 GiB free. On a panel
	// whose rehearsal has to build the archive to check it, two is the
	// honest figure and the layout says so.
	restores := e.restores()
	need := reassemble.RehearsalBytes(sourceBytes, e.provider.Layout())
	var until time.Time
	if scheduled {
		if err := roomToRehearse(account, need, restores); err != nil {
			return nil, nil, err
		}
		// Nobody is waiting for this one, and the backups are. It is
		// given until shortly before the next of them and no longer.
		if fires, found := e.nextScheduleFire(time.Now()); found {
			until = fires.Add(-rehearseClearBefore)
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, until)
			defer cancel()
		}
	}
	dir, err := restores.Allocate("drill-"+account, need)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if releaseErr := restores.Release(dir); releaseErr != nil {
			e.log.Error("release drill scratch", "path", dir.Path, "error", releaseErr)
		}
	}()

	rebuilt, err := reassemble.Run(ctx, e.runner, reassemble.Request{
		Account:    account,
		SnapshotID: newest.ID,
		WorkDir:    dir.Path,
		Repo:       repo,
		Layout:     e.provider.Layout(),
		// The tar answers nothing the tree does not, and costs the same
		// disk again to write.
		TreeOnly: true,
	})
	if err != nil {
		return nil, nil, e.outOfTime(ctx, account, until, err)
	}
	checks, err = reassemble.Verify(ctx, rebuilt)
	return checks, rebuilt.Skipped, e.outOfTime(ctx, account, until, err)
}

// outOfTime says a rehearsal was stopped by its own deadline when that
// is why it ended, rather than whatever the command that was stopped
// said on its way out.
func (e *Engine) outOfTime(ctx context.Context, account string, until time.Time, err error) error {
	if err == nil || until.IsZero() || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return err
	}
	return &OutOfTimeToRehearse{Account: account, Until: until}
}

// QueueDrill asks for a rehearsal of an account's newest backup.
//
// It goes through the same queue as everything else, so it cannot run
// alongside a backup or restore of the same account and shows up in
// history with what it checked.
func (e *Engine) QueueDrill(ctx context.Context, account string) (nodestore.Restore, error) {
	return e.queueDrill(ctx, account, false)
}

// AddDestination stores a destination and the repository that will live in
// it, sealing the credentials on the way past.
func (e *Engine) AddDestination(dest nodestore.Destination, secrets map[string]string,
	repositoryPath string) (nodestore.Destination, nodestore.Repository, error) {

	spec := destination.Spec{
		Type: destination.Type(dest.Type), Config: dest.Config, Secrets: secrets,
	}
	// Fail here, with a message an operator can read, rather than at two
	// in the morning on the first scheduled run.
	if _, err := destination.Build(spec); err != nil {
		return nodestore.Destination{}, nodestore.Repository{}, err
	}

	secretID, err := SealCredentials(e.store, e.vault, secrets)
	if err != nil {
		return nodestore.Destination{}, nodestore.Repository{}, err
	}
	dest.CredentialsSecretID = secretID

	stored, err := e.store.PutDestination(dest)
	if err != nil {
		return nodestore.Destination{}, nodestore.Repository{}, err
	}

	repo, err := e.newRepository(stored.ID, repositoryPath)
	if err != nil {
		return nodestore.Destination{}, nodestore.Repository{}, err
	}
	return stored, repo, nil
}

// newRepository creates the repository record for a destination, with its
// own generated password sealed in the vault.
func (e *Engine) newRepository(destinationID, path string) (nodestore.Repository, error) {
	password, err := vault.GenerateMasterKey()
	if err != nil {
		return nodestore.Repository{}, err
	}
	passwordID, err := SealRepositoryPassword(e.store, e.vault, password)
	if err != nil {
		return nodestore.Repository{}, err
	}
	return e.store.PutRepository(nodestore.Repository{
		DestinationID: destinationID, Path: path, PasswordSecretID: passwordID,
	})
}

// RunPolicyNow queues every account a schedule covers, immediately.
//
// It deliberately leaves the schedule's last-fired time alone: running one
// by hand is extra work, not a replacement for tonight's run, and moving
// the marker would skip that.
func (e *Engine) RunPolicyNow(ctx context.Context, policyID string) (queued int, skipped []string, err error) {
	policy, err := e.store.Policy(policyID)
	if err != nil {
		return 0, nil, err
	}
	if len(policy.RepositoryIDs) == 0 {
		return 0, nil, fmt.Errorf(
			"node: %q has no destination, so there is nowhere to send a backup", policy.Name)
	}

	accounts, err := e.accountsFor(ctx, policy)
	if err != nil {
		return 0, nil, err
	}
	if len(accounts) == 0 {
		return 0, nil, fmt.Errorf("node: %q covers no accounts", policy.Name)
	}

	for _, account := range accounts {
		if _, err := e.QueueBackup(policy.ID, account); err != nil {
			// Almost always because that account is already being backed
			// up, which is a skip rather than a failure.
			e.log.Warn("skipped account on a manual run",
				"policy", policy.Name, "account", account, "reason", err)
			skipped = append(skipped, account)
			continue
		}
		queued++
	}
	e.log.Info("schedule run by hand",
		"policy", policy.Name, "queued", queued, "skipped", len(skipped))
	return queued, skipped, nil
}

// ReadyDownload finds an archive already rebuilt for an account and still
// on disk, so pressing Download can hand it over rather than rebuilding
// something that is right there.
func (e *Engine) ReadyDownload(account string) (nodestore.Restore, bool) {
	restores, err := e.store.Restores(0)
	if err != nil {
		return nodestore.Restore{}, false
	}
	for _, restore := range restores {
		if restore.Account != account || restore.Status != job.StatusSuccess {
			continue
		}
		if restore.ArchivePath == "" || restore.Applied {
			continue
		}
		if _, _, _, err := e.statArchive(restore); err != nil {
			continue
		}
		// Restores come back newest first.
		return restore, true
	}
	return nodestore.Restore{}, false
}

// QueueDownload asks for an account's newest backup to be rebuilt into an
// archive that can then be downloaded.
//
// It is a restore that is deliberately not applied: the archive is left on
// this server for someone to fetch, and nothing on the live account is
// touched.
func (e *Engine) QueueDownload(ctx context.Context, account string) (nodestore.Restore, error) {
	repositories, err := e.store.Repositories()
	if err != nil {
		return nodestore.Restore{}, err
	}

	var (
		newest     resticrun.Snapshot
		newestRepo string
		lastErr    error
	)
	for _, repository := range repositories {
		if repository.InitialisedAt == nil {
			continue
		}
		snapshots, err := e.Snapshots(ctx, repository.ID, account)
		if err != nil {
			// One unreachable destination should not stop us looking in
			// the others.
			lastErr = err
			continue
		}
		for _, snapshot := range snapshots {
			if snapshot.Time.After(newest.Time) {
				newest, newestRepo = snapshot, repository.ID
			}
		}
	}

	if newestRepo == "" {
		if lastErr != nil {
			return nodestore.Restore{}, fmt.Errorf(
				"node: no backup of %s could be found: %w", account, lastErr)
		}
		return nodestore.Restore{}, fmt.Errorf("node: %s has no backup yet", account)
	}

	return e.QueueRestore(nodestore.Restore{
		Account:      account,
		RepositoryID: newestRepo,
		SnapshotID:   newest.ID,
		Kind:         protocol.RestoreAccount,
	})
}

// OpenArchiveForDownload opens the archive a finished restore produced.
//
// The path comes from this node's own state file rather than from a
// request, but it still becomes an open() as root on a server whose other
// users are not trusted, so it is checked rather than believed:
//
//   - symlinks are resolved on both the staging root and the target before
//     containment is decided, because a lexical prefix check is satisfied
//     by a symlink pointing anywhere;
//   - containment is decided with filepath.Rel, so a sibling directory
//     whose name merely starts with the root's cannot pass;
//   - the file is opened with O_NOFOLLOW, so a symlink swapped in at the
//     leaf between the check and the open is refused rather than followed.
//
// The caller closes the file.
func (e *Engine) OpenArchiveForDownload(restoreID string) (file *os.File, filename string, size int64, err error) {
	restore, err := e.store.Restore(restoreID)
	if err != nil {
		return nil, "", 0, err
	}
	resolved, filename, size, err := e.statArchive(restore)
	if err != nil {
		return nil, "", 0, err
	}

	file, err = os.OpenFile(resolved, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, "", 0, fmt.Errorf("node: open the archive: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, "", 0, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, "", 0, fmt.Errorf("node: that archive is not a regular file")
	}
	return file, filename, info.Size(), nil
}

// deliverToHome writes a finished copy into the account's own home
// directory, on a panel that cannot hand a file to the browser and only
// when the account page asked for that. The archive stays in staging as
// well, as every copy does, and goes when the retention passes.
//
// A copy that could not be written is a failed restore: the whole point
// of it was a file the customer can reach, and the usual reason is a home
// directory with no room for one.
func (e *Engine) deliverToHome(ctx context.Context, stored *nodestore.Restore) {
	if !stored.DeliverToHome || stored.Applied || stored.Account == "" ||
		stored.Status != job.StatusSuccess || stored.ArchivePath == "" {
		return
	}
	deliverer, ok := e.provider.(panel.HomeDeliverer)
	if !ok {
		return
	}
	_, _, _, err := e.statArchive(*stored)
	if err == nil {
		var path string
		path, err = deliverer.DeliverToHome(ctx, stored.Account, stored.ArchivePath,
			deliveredName(*stored))
		if err == nil {
			stored.DeliveredPath = path
			return
		}
	}
	e.log.Error("deliver a copy into the home directory",
		"restore_id", stored.ID, "account", stored.Account, "error", err)
	stored.Status = job.StatusFailed
	stored.Error = err.Error()
	stored.Hint = "The copy could not be saved in your home directory. " +
		"Make room there -- it needs about the size of what you asked for -- and ask again."
}

// deliveredName is what a copy is called in the account's home directory:
// the account, what was asked for, and enough of the restore's identifier
// that two copies of the same thing are two files -- a second copy must
// not overwrite the first while it is being downloaded, and the sweep
// of the first must not remove the second. The archive's own suffix is
// kept; the rest is letters, digits, dot, dash and underscore, which is
// all a file name delivered into a home directory is allowed to be.
func deliveredName(stored nodestore.Restore) string {
	what := "account"
	if stored.Kind != protocol.RestoreAccount {
		what = "basket"
		if selections := stored.Selections(); len(selections) == 1 {
			what = selections[0].Kind
		}
	}
	suffix := ".tar"
	for _, known := range []string{".tar.zst", ".tar.gz", ".tar"} {
		if strings.HasSuffix(stored.ArchivePath, known) {
			suffix = known
			break
		}
	}
	id := stored.ID
	if len(id) > 8 {
		id = id[:8]
	}
	return stored.Account + "-" + what + "-" + id + suffix
}

// sweepDelivered removes the copies written into home directories whose
// retention has passed, as the accounts they were written for. A copy
// whose account name has changed hands since is not removed: the file at
// that path is the next holder's, whatever it is called.
func (e *Engine) sweepDelivered(ctx context.Context, cutoff time.Time) {
	deliverer, ok := e.provider.(panel.HomeDeliverer)
	if !ok {
		return
	}
	restores, err := e.store.Restores(1000)
	if err != nil {
		e.log.Error("list restores to sweep delivered copies", "error", err)
		return
	}
	for _, restore := range restores {
		if restore.DeliveredPath == "" || restore.FinishedAt == nil || restore.FinishedAt.After(cutoff) {
			continue
		}
		if e.BelongsToCurrentHolder(restore) {
			err := deliverer.RemoveFromHome(ctx, restore.Account, restore.DeliveredPath)
			switch {
			case errors.Is(err, panel.ErrNoSuchAccount):
				// The home directory went with the account, so the copy
				// went too. Retrying would fail the same way every tick.
				e.log.Info("a delivered copy's account is gone, so the copy went with it",
					"restore_id", restore.ID, "account", restore.Account)
			case err != nil:
				// Anything else leaves the copy on disk: keep the record
				// so the next sweep tries again.
				e.log.Error("remove a delivered copy", "restore_id", restore.ID,
					"account", restore.Account, "error", err)
				continue
			default:
				e.log.Info("removed a delivered copy nobody came back for",
					"restore_id", restore.ID, "account", restore.Account)
			}
		}
		restore.DeliveredPath = ""
		if _, err := e.store.PutRestore(restore); err != nil {
			e.log.Error("record a swept copy", "restore_id", restore.ID, "error", err)
		}
	}
}

// statArchive resolves a restore's archive and checks it is where this node
// puts them, without opening it.
func (e *Engine) statArchive(restore nodestore.Restore) (path, filename string, size int64, err error) {
	if restore.Status != job.StatusSuccess || restore.ArchivePath == "" {
		return "", "", 0, fmt.Errorf("node: that restore produced no archive")
	}

	// Both sides are resolved before containment is decided: a lexical
	// prefix check is satisfied by a symlink pointing anywhere.
	resolved, err := filepath.EvalSymlinks(restore.ArchivePath)
	if err != nil {
		return "", "", 0, fmt.Errorf(
			"node: the archive is gone — it is replaced when the account is rebuilt "+
				"again: %w", err)
	}
	// An archive is in the staging directory, or in the one restores are
	// rebuilt in when that is somewhere else.
	inside := false
	for _, manager := range e.workManagers() {
		root, err := filepath.EvalSymlinks(manager.Root)
		if err != nil {
			if manager == e.staging {
				return "", "", 0, fmt.Errorf("node: resolve the staging area: %w", err)
			}
			continue
		}
		relative, err := filepath.Rel(root, resolved)
		if err == nil && relative != ".." &&
			!strings.HasPrefix(relative, ".."+string(filepath.Separator)) &&
			!filepath.IsAbs(relative) {
			inside = true
			break
		}
	}
	if !inside {
		return "", "", 0, fmt.Errorf("node: that archive is not in the staging area")
	}

	info, err := os.Lstat(resolved)
	if err != nil {
		return "", "", 0, fmt.Errorf("node: the archive is gone: %w", err)
	}
	return resolved, filepath.Base(resolved), info.Size(), nil
}

const (
	// watchEvery is how often the overdue and stuck checks run. Long
	// enough that reading the account registry costs nothing, short
	// enough that a stuck run is reported the same hour it wedges.
	watchEvery = 5 * time.Minute
	// probeEvery is how often each destination is reached for. Every
	// reach is a login on somebody's server, and a backup that cannot get
	// there says so itself.
	probeEvery = upkeepEvery
)

// restoreSelections carries a stored restore's parts onto the wire.
func restoreSelections(stored nodestore.Restore) []protocol.RestoreSelection {
	if len(stored.Items) == 0 {
		return nil
	}
	selections := make([]protocol.RestoreSelection, 0, len(stored.Items))
	for _, item := range stored.Items {
		selections = append(selections, protocol.RestoreSelection{
			Kind: item.Kind, Names: item.Names,
		})
	}
	return selections
}

// errorText is an error as a log value, and the empty string for no error.
// A log line whose error field is always present is one that can be read
// the same way whether the thing worked or not.
func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
