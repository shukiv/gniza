package directadmin

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/shukiv/gniza/internal/layout/dabackup"
	"github.com/shukiv/gniza/internal/panel"
	"github.com/shukiv/gniza/internal/pkgacct"
)

func nativeHost(t *testing.T) *Real {
	t.Helper()
	r := fakeHost(t, "studio")
	conf := filepath.Join(r.DataDir, "studio", "user.conf")
	if err := os.WriteFile(conf, []byte("username=studio\nusertype=user\ndomain=studio.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.NativeRoot = filepath.Join(t.TempDir(), "native")
	r.lookupUser = func(string) (*user.User, error) { return user.Current() }
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r.BinaryPath = filepath.Join(t.TempDir(), "directadmin")
	script := "#!/bin/sh\nGNIZA_NATIVE_HELPER=1 exec '" + strings.ReplaceAll(binary, "'", "'\\''") + "' -test.run=^TestNativeCommandProcess$ -- \"$@\"\n"
	if err := os.WriteFile(r.BinaryPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GNIZA_NATIVE_CAPTURE", filepath.Join(t.TempDir(), "task"))
	t.Setenv("GNIZA_NATIVE_DATADIR", r.DataDir)
	return r
}

func privateStaging(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A subprocess fixture exercises actual exec, argument boundaries, output
// parsing, filesystem handoff and cancellation, without a hosting panel.
func TestNativeCommandProcess(t *testing.T) {
	if os.Getenv("GNIZA_NATIVE_HELPER") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	scenario := os.Getenv("GNIZA_NATIVE_SCENARIO")
	var task url.Values
	if args[0] == "admin-backup" {
		task = url.Values{"action": {"backup"}, "select0": {strings.TrimPrefix(args[2], "--user=")},
			"local_path": {strings.TrimPrefix(args[1], "--destination=")}, "owner": {"admin"}, "type": {"admin"},
			"value": {"multiple"}, "where": {"local"}, "when": {"now"}}
	} else {
		if args[0] != "taskq" || len(args) != 2 || !strings.HasPrefix(args[1], "--run=") {
			os.Exit(2)
		}
		var err error
		task, err = url.ParseQuery(strings.TrimPrefix(args[1], "--run="))
		if err != nil {
			os.Exit(2)
		}
	}
	if err := os.WriteFile(os.Getenv("GNIZA_NATIVE_CAPTURE"), []byte(task.Encode()), 0o600); err != nil {
		os.Exit(2)
	}
	// What DirectAdmin would create files under.
	mask := syscall.Umask(0)
	syscall.Umask(mask)
	_ = os.WriteFile(os.Getenv("GNIZA_NATIVE_CAPTURE")+".umask", []byte(fmt.Sprintf("%03o", mask)), 0o600)
	if scenario == "wrong-task" {
		task.Set("select1", "victim")
	}
	fmt.Printf("2026/09/08 05:41:22  info executing task            task=%s\n", task.Encode())
	if scenario == "cancel" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if task.Get("action") == "backup" && scenario != "missing-archive" {
		account := task.Get("select0")
		identity := account
		if scenario == "wrong-identity" {
			identity = "victim"
		}
		archive := filepath.Join(task.Get("local_path"), "user.admin."+account+".tar.zst")
		// A DirectAdmin that honours the selection writes the account's
		// records and its messages and nothing of the account's own
		// files. One that does not -- the "ignores-selection" scenario --
		// writes the whole account whatever it was asked for.
		switch {
		case task.Get("what") == "select" && scenario != "ignores-selection":
			// The real one includes the messages unless the client said
			// it knows what email_data is -- measured on 1.709, and the
			// difference between a 15 MB archive and a 296 MB one.
			writeLeanNativeArchive(t, archive, identity, task.Get("email_data_aware") != "yes")
		case scenario == "root-owned-home":
			writeNativeArchiveWith(t, archive, identity, map[string]string{
				"backup/home.tar": nestedHomeTar(t),
			})
		default:
			writeNativeArchive(t, archive, identity)
		}
		if scenario == "symlink" {
			if err := os.Rename(archive, archive+".held"); err != nil {
				os.Exit(2)
			}
			if err := os.Symlink(archive+".held", archive); err != nil {
				os.Exit(2)
			}
		}
		if scenario == "hardlink" {
			if err := os.Link(archive, archive+".held"); err != nil {
				os.Exit(2)
			}
		}
	} else if task.Get("action") == "restore" {
		if _, err := os.Stat(filepath.Join(task.Get("local_path"), task.Get("select0"))); err != nil {
			os.Exit(2)
		}
		// What the account DirectAdmin reads the archive as would meet on
		// the way to it: the mode of the directory above the output.
		if info, err := os.Stat(filepath.Dir(task.Get("local_path"))); err == nil {
			_ = os.WriteFile(os.Getenv("GNIZA_NATIVE_CAPTURE")+".mode", []byte(fmt.Sprintf("%o", info.Mode().Perm())), 0o600)
		}
		// DirectAdmin's restore creates the account when the server does
		// not have it, from the user.conf in the archive.
		if dataDir := os.Getenv("GNIZA_NATIVE_DATADIR"); dataDir != "" {
			account, err := dabackup.ArchiveAccount(task.Get("select0"))
			if err != nil {
				os.Exit(2)
			}
			conf := filepath.Join(dataDir, account, "user.conf")
			if _, err := os.Stat(conf); err != nil {
				if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
					os.Exit(2)
				}
				if err := os.WriteFile(conf, []byte("username="+account+"\nusertype=user\n"), 0o600); err != nil {
					os.Exit(2)
				}
			}
		}
	}
	if scenario == "failure-zero" {
		fmt.Println("2026/09/08 05:41:23 error running backup task       error=error code 1: disk full")
	}
	if scenario == "failure-dump" {
		// The shape DirectAdmin gave on .58 on 2026-11-09: the cause at the
		// end of a record whose start is the task's options.
		fmt.Println("2026/09/08 05:41:23 error running backup task       data=map[action:[backup] select0:[studio]] " +
			"error=error code 1: Database: exporting database \"studio_wp\": exit status 3: mysqldump: Error 1412: " +
			"Table definition has changed, please retry transaction when dumping table `wp_wffilemods` at row: 0")
		fmt.Println()
		fmt.Println(" <5:41:23>")
	}
	if scenario == "overflow" {
		fmt.Print(strings.Repeat("x", (1<<20)+1))
	}
	if scenario != "no-completion" {
		fmt.Printf("2026/09/08 05:41:23  info finished task             duration=739ms task=%s\n", task.Encode())
	}
	// DirectAdmin runs the server's post-hooks after a restore that
	// created the account, and they outlive the task by a second or two.
	if scenario == "post-hook" || os.Getenv("GNIZA_NATIVE_LINGER") == "1" {
		child := exec.Command("sleep", "2")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
	}
	if scenario == "exit-failure" {
		os.Exit(1)
	}
	os.Exit(0)
}

// writeLeanNativeArchive is what DirectAdmin writes for a backup that
// asked for everything except "domain": no domains/, no nested home
// archive. withMail is what it does for a client that did not say
// email_data_aware=yes: the messages come along anyway.
func writeLeanNativeArchive(t *testing.T, filename, account string, withMail bool) {
	t.Helper()
	f, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zstd.NewWriter(f, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	tarball := tar.NewWriter(z)
	members := map[string]string{
		"backup/user.conf":           "username=" + account + "\nusertype=user\n",
		"backup/backup_options.list": "email\nsubdomain\n",
	}
	if withMail {
		members["imap/studio.example/hi/Maildir/new/1"] = "a message"
	}
	for name, body := range members {
		if err := tarball.WriteHeader(&tar.Header{
			Name: name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarball.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarball.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeNativeArchive(t *testing.T, filename, account string) {
	t.Helper()
	writeNativeArchiveWith(t, filename, account, nil)
}

func writeNativeArchiveWith(t *testing.T, filename, account string, extra map[string]string) {
	t.Helper()
	f, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zstd.NewWriter(f, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	tarball := tar.NewWriter(z)
	members := map[string]string{"backup/user.conf": "username=" + account + "\nusertype=user\n", "domains/studio.example/public_html/index.html": "fixture"}
	for name, body := range extra {
		members[name] = body
	}
	for name, body := range members {
		if err := tarball.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarball.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tarball.Close(), z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// nestedHomeTar is the account's own files as DirectAdmin packs them,
// with one of them owned by root: the shape six accounts on the
// validation host are in.
func nestedHomeTar(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	tarball := tar.NewWriter(&out)
	for _, member := range []struct {
		name string
		uid  int
	}{{"public_html/index.php", 1005}, {"public_html/wp-config.php", 0}} {
		body := "<?php\n"
		if err := tarball.WriteHeader(&tar.Header{
			Name: member.name, Mode: 0o644, Size: int64(len(body)),
			Typeflag: tar.TypeReg, Uid: member.uid, Gid: 1005,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarball.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarball.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestNativeStageProducesVerifiedPrivateZstdArchive(t *testing.T) {
	r := nativeHost(t)
	staging := privateStaging(t)
	payload, err := r.Stage(t.Context(), panel.StageRequest{Account: panel.AccountInfo{User: "studio"}, StagingDir: staging, Mode: pkgacct.ModeMonolithic})
	if err != nil {
		t.Fatal(err)
	}
	if payload.Mode != pkgacct.ModeMonolithic || !payload.Degraded || len(payload.Parts) != 1 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	archive := payload.Parts[0].Path
	if filepath.Dir(archive) != staging {
		t.Fatalf("payload outside private staging: %s", archive)
	}
	if err := r.Layout().ValidateArchive(t.Context(), archive, "studio"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(archive)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("archive is not private: %v %v", info, err)
	}
	contents, err := os.ReadFile(os.Getenv("GNIZA_NATIVE_CAPTURE"))
	if err != nil {
		t.Fatal(err)
	}
	task, _ := url.ParseQuery(string(contents))
	if task.Get("local_path") == staging {
		t.Fatal("root-private staging was passed to DirectAdmin")
	}
	if _, err := os.Stat(task.Get("local_path")); !os.IsNotExist(err) {
		t.Fatalf("native scratch remained: %v", err)
	}
	if info, _ := os.Stat(staging); info.Mode().Perm() != 0o700 {
		t.Fatal("staging permissions were broadened")
	}
}

func TestNativeStageNeverAcceptsFailedStaleOrUntrustedOutput(t *testing.T) {
	for _, scenario := range []string{"failure-zero", "exit-failure", "wrong-task", "wrong-identity", "symlink", "hardlink", "overflow", "no-completion", "missing-archive"} {
		t.Run(scenario, func(t *testing.T) {
			r := nativeHost(t)
			t.Setenv("GNIZA_NATIVE_SCENARIO", scenario)
			staging := privateStaging(t)
			// A stale archive must never turn a failed native run into success.
			old := filepath.Join(staging, "user.admin.studio.tar.zst")
			writeNativeArchive(t, old, "studio")
			before, _ := os.ReadFile(old)
			if _, err := r.Stage(t.Context(), panel.StageRequest{Account: panel.AccountInfo{User: "studio"}, StagingDir: staging, Mode: pkgacct.ModeMonolithic}); err == nil {
				t.Fatal("invalid native backup reported success")
			}
			after, _ := os.ReadFile(old)
			if string(before) != string(after) {
				t.Fatal("stale archive overwritten")
			}
		})
	}
}

// What DirectAdmin says went wrong leads the error, so the sentence an
// operator reads first is the cause rather than the task it came from.
func TestANativeFailureSaysWhyFirst(t *testing.T) {
	for scenario, want := range map[string]string{
		"failure-zero": "reported an error: error code 1: disk full; inspect its transcript",
		"failure-dump": `reported an error: error code 1: Database: exporting database "studio_wp": exit status 3: ` +
			"mysqldump: Error 1412: Table definition has changed, please retry transaction when dumping table " +
			"`wp_wffilemods` at row: 0; inspect its transcript",
	} {
		t.Run(scenario, func(t *testing.T) {
			r := nativeHost(t)
			t.Setenv("GNIZA_NATIVE_SCENARIO", scenario)
			_, err := r.Stage(t.Context(), panel.StageRequest{Account: panel.AccountInfo{User: "studio"},
				StagingDir: privateStaging(t), Mode: pkgacct.ModeMonolithic})
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("the error does not lead with why it failed:\n%v", err)
			}
		})
	}
}

func TestNativeStageRejectsWrongIdentityWithoutStaleOutput(t *testing.T) {
	r := nativeHost(t)
	t.Setenv("GNIZA_NATIVE_SCENARIO", "wrong-identity")
	staging := privateStaging(t)
	if _, err := r.Stage(t.Context(), panel.StageRequest{Account: panel.AccountInfo{User: "studio"}, StagingDir: staging, Mode: pkgacct.ModeMonolithic}); err == nil {
		t.Fatal("foreign archive accepted")
	}
	if files, _ := os.ReadDir(staging); len(files) != 0 {
		t.Fatal("invalid handoff remained")
	}
}

func TestNativeOperationsSerializePerAccount(t *testing.T) {
	r := nativeHost(t)
	w, err := r.nativeWorkspace("studio")
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	if _, err := r.nativeWorkspace("studio"); err == nil {
		t.Fatal("concurrent native operation accepted")
	}
}

func TestNativeOperationCancellation(t *testing.T) {
	r := nativeHost(t)
	t.Setenv("GNIZA_NATIVE_SCENARIO", "cancel")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err := r.Stage(ctx, panel.StageRequest{Account: panel.AccountInfo{User: "studio"}, StagingDir: privateStaging(t), Mode: pkgacct.ModeMonolithic})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wanted cancellation, got %v", err)
	}
	w, err := r.nativeWorkspace("studio")
	if err != nil {
		t.Fatal("lock not released after cancelled command: ", err)
	}
	w.close()
}

func TestNativeRestoreUsesOneInlineTaskAndExplicitOverwrite(t *testing.T) {
	for _, scenario := range []string{"", "failure-zero", "wrong-task", "no-completion"} {
		t.Run(scenario, func(t *testing.T) {
			r := nativeHost(t)
			t.Setenv("GNIZA_NATIVE_SCENARIO", scenario)
			archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
			writeNativeArchive(t, archive, "studio")
			transcript, err := r.Apply(t.Context(), archive, panel.ApplyOptions{Overwrite: true, Unrestricted: true})
			if (err != nil) != (scenario != "") {
				t.Fatalf("unexpected result: %v\n%s", err, transcript)
			}
			data, readErr := os.ReadFile(os.Getenv("GNIZA_NATIVE_CAPTURE"))
			if readErr != nil {
				t.Fatal(readErr)
			}
			task, _ := url.ParseQuery(string(data))
			if task.Get("select0") != filepath.Base(archive) || task.Has("select1") || task.Get("action") != "restore" {
				t.Fatalf("wrong task: %v", task)
			}
			if _, err := os.Stat(archive); err != nil {
				t.Fatal("input archive changed: ", err)
			}
		})
	}
}

func TestNativeRestoreRefusesUnsupportedSafetyOptionsBeforeRunning(t *testing.T) {
	r := nativeHost(t)
	for _, opts := range []panel.ApplyOptions{{}, {Overwrite: true}, {Unrestricted: true}, {Overwrite: true, Unrestricted: true, SkipDNS: true}, {Overwrite: true, Unrestricted: true, NewUser: "victim"}} {
		if _, err := r.Apply(t.Context(), "/absent/user.admin.studio.tar", opts); !errors.Is(err, ErrUnverified) {
			t.Fatalf("unsupported options %+v: %v", opts, err)
		}
	}
	if _, err := os.Stat(os.Getenv("GNIZA_NATIVE_CAPTURE")); !os.IsNotExist(err) {
		t.Fatal("native restore was executed")
	}
}

func TestAccountSizeIncludesHomeAndDatabaseData(t *testing.T) {
	r := fakeHost(t, "studio")
	r.MysqlPath = filepath.Join(t.TempDir(), "mysql")
	script := "#!/bin/sh\ncase \"$*\" in\n*information_schema.tables*) printf '1024\\n';;\n*) printf 'studio_wp\\nvictim_wp\\n';;\nesac\n"
	if err := os.WriteFile(r.MysqlPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.HomeRoot, "studio", "example.txt"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := r.Account(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	if info.SizeBytes != 1029 || len(info.Databases) != 1 || info.Databases[0] != "studio_wp" {
		t.Fatalf("wrong account inventory: %+v", info)
	}
}

// A cache file deleted while the home is measured cost "dorin" on .10 its
// whole backup on 2026-12-28. A name gone between the listing and the stat
// is ordinary; the home itself gone, or a directory that cannot be read,
// still fails.
func TestAFileThatVanishesWhileTheHomeIsMeasuredIsNotAnError(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "stays"), []byte("1234567"), 0o600); err != nil {
		t.Fatal(err)
	}
	var total uint64
	count := addHomeSize(t.Context(), home, nil, &total)
	if err := filepath.Walk(home, count); err != nil {
		t.Fatal(err)
	}
	gone := &os.PathError{Op: "lstat", Path: filepath.Join(home, "cache", "options"), Err: syscall.ENOENT}
	if err := count(gone.Path, nil, gone); err != nil {
		t.Errorf("a file that went while the walk was running failed the account: %v", err)
	}
	if err := count(home, nil, &os.PathError{Op: "lstat", Path: home, Err: syscall.ENOENT}); err == nil {
		t.Error("a home that went while it was measured was measured as empty")
	}
	if err := count(filepath.Join(home, "locked"), nil, &os.PathError{Op: "open", Path: "locked", Err: syscall.EACCES}); err == nil {
		t.Error("a directory that could not be read was measured as empty")
	}
	if total != 7 {
		t.Errorf("the home measured %d bytes, want 7", total)
	}
}

func TestNativeSpaceAndPrivateStagingAreCheckedBeforeCommand(t *testing.T) {
	for _, public := range []bool{false, true} {
		r := nativeHost(t)
		staging := privateStaging(t)
		if public {
			if err := os.Chmod(staging, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_, err := r.Stage(t.Context(), panel.StageRequest{Account: panel.AccountInfo{User: "studio", SizeBytes: ^uint64(0)}, StagingDir: staging, Mode: pkgacct.ModeMonolithic})
		if err == nil {
			t.Fatal("unsafe staging accepted")
		}
		if _, err := os.Stat(os.Getenv("GNIZA_NATIVE_CAPTURE")); !os.IsNotExist(err) {
			t.Fatal("command ran before preflight")
		}
	}
}

// fakeMySQL answers the two questions the provider asks a database
// server: which databases an account has, and how much they weigh.
func fakeMySQL(t *testing.T, r *Real, present ...string) {
	t.Helper()
	r.MysqlPath = filepath.Join(t.TempDir(), "mysql")
	script := "#!/bin/sh\ncase \"$*\" in\n*information_schema.tables*) printf '0\\n';;\n*) printf '" +
		strings.Join(present, "\\n") + "\\n';;\nesac\n"
	if err := os.WriteFile(r.MysqlPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

// TestARestoreThatDidNotPutTheDatabasesBackIsNotASuccess is the same rule
// the cPanel side already has, for the panel that reaches it differently.
//
// DirectAdmin's restore is one task carried out by several modules. The
// native transcript is checked for error records, but a module that puts
// the files back and not the databases is the failure this program was
// written after: the account is there afterwards, the website answers,
// and the shop's orders are gone. Nobody looks again, because the restore
// said it worked.
//
// What the archive says the account's databases are is what has to be on
// the account when the restore is over. The names come out of the archive
// itself, not out of a filename or a tag.
func TestARestoreThatDidNotPutTheDatabasesBackIsNotASuccess(t *testing.T) {
	archiveWith := func(t *testing.T) string {
		t.Helper()
		archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
		writeNativeArchiveWith(t, archive, "studio", map[string]string{
			"backup/studio_shop.sql": "-- dump\n",
			"backup/studio_wp.sql":   "-- dump\n",
		})
		return archive
	}
	whole := panel.ApplyOptions{Overwrite: true, Unrestricted: true}

	// DirectAdmin said yes and put neither database back.
	r := nativeHost(t)
	fakeMySQL(t, r)
	_, err := r.Apply(t.Context(), archiveWith(t), whole)
	if err == nil {
		t.Fatal("a restore that put none of the databases back was reported as a success")
	}
	for _, name := range []string{"studio_shop", "studio_wp"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not name %s: %v", name, err)
		}
	}

	// One of the two, which is the shape a single failed module leaves.
	r = nativeHost(t)
	fakeMySQL(t, r, "studio_wp")
	_, err = r.Apply(t.Context(), archiveWith(t), whole)
	if err == nil {
		t.Fatal("a restore missing one of two databases was reported as a success")
	}
	if strings.Contains(err.Error(), "studio_wp") || !strings.Contains(err.Error(), "studio_shop") {
		t.Errorf("the error should name only the database that is missing: %v", err)
	}

	// And the restore that worked passes. A database the account has
	// gained since the backup is not a reason to fail a restore.
	r = nativeHost(t)
	fakeMySQL(t, r, "studio_shop", "studio_wp", "studio_later")
	if _, err := r.Apply(t.Context(), archiveWith(t), whole); err != nil {
		t.Errorf("a restore that put the databases back was reported as failed: %v", err)
	}
}

// TestACustomerSQLFileIsNotOneOfTheAccountsDatabases covers what a
// customer keeps in their own web root.
//
// A .sql file in public_html is one of the most ordinary things on a
// hosting account: phpMyAdmin writes one on every export, and the popular
// WordPress migration plugins leave one behind. It is named after the
// database it came from, so it carries the account prefix, and it stays
// there long after that database has been dropped.
//
// Counting it as one of the account's databases would fail a restore that
// worked, for an account that is fine, every time -- and a restore
// reported as failed is a restore somebody runs again. Only the dumps
// DirectAdmin's own backup writes are the account's databases.
func TestACustomerSQLFileIsNotOneOfTheAccountsDatabases(t *testing.T) {
	r := nativeHost(t)
	fakeMySQL(t, r, "studio_shop")
	archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
	writeNativeArchiveWith(t, archive, "studio", map[string]string{
		"backup/studio_shop.sql":                            "-- dump\n",
		"domains/studio.example/public_html/studio_old.sql": "-- the customer's own export\n",
	})
	if _, err := r.Apply(t.Context(), archive, panel.ApplyOptions{Overwrite: true, Unrestricted: true}); err != nil {
		t.Errorf("a restore was failed over a file in the customer's web root: %v", err)
	}
}

// An archive that names no databases fails nothing. DirectAdmin may carry
// its dumps somewhere this cannot read them -- nested inside another
// compressed member, for one -- and a check that cannot see them must
// stay silent rather than fail every restore of an account that has them.
func TestARestoreIsNotFailedForDatabasesTheArchiveDoesNotName(t *testing.T) {
	// No fake database client: an archive that names no databases must
	// not ask the database server anything, so a restore is never failed
	// because that server could not be reached.
	r := nativeHost(t)
	archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
	writeNativeArchive(t, archive, "studio")
	if _, err := r.Apply(t.Context(), archive, panel.ApplyOptions{Overwrite: true, Unrestricted: true}); err != nil {
		t.Errorf("a restore was failed over databases the archive does not name: %v", err)
	}
}

// TestASweepClearsAWorkspaceAKilledRunLeft covers gigabytes found on a
// live server: the service was restarted while an account was being
// staged, so the deferred close never ran and 1.9 GiB of that account's
// archive stayed under the native root. The disk it filled is the one the
// next night's backups are refused for want of.
func TestASweepClearsAWorkspaceAKilledRunLeft(t *testing.T) {
	r := nativeHost(t)
	w, err := r.nativeWorkspace("studio")
	if err != nil {
		t.Fatal(err)
	}
	left := w.path
	// What a killed process leaves: the directory, and no lock held by
	// anyone, because the process that held it is gone.
	if err := w.lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "output", "big"), []byte("archive"), 0o600); err != nil {
		t.Fatal(err)
	}

	swept, err := r.SweepNativeWorkspaces()
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if swept != 1 {
		t.Errorf("swept = %d, want 1", swept)
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Errorf("the workspace is still there: %v", err)
	}
}

// TestASweepLeavesAWorkspaceThatIsInUse is why the sweep takes each
// account's own lock first. An operator running a restore by hand while
// the service restarts must not have the archive removed underneath them.
func TestASweepLeavesAWorkspaceThatIsInUse(t *testing.T) {
	r := nativeHost(t)
	w, err := r.nativeWorkspace("studio")
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()

	swept, err := r.SweepNativeWorkspaces()
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if swept != 0 {
		t.Errorf("swept = %d, want 0: the lock is held", swept)
	}
	if _, err := os.Stat(w.path); err != nil {
		t.Errorf("a workspace in use was removed: %v", err)
	}
}

// The staging preflight for a backup that reads the home in place needs
// what that backup writes, which is the mail and the database dumps and
// nothing else under the home. Measured in the same walk that measures
// the account, because a second walk of a 19.7 GiB home costs what this
// exists to save.
func TestAccountAlsoMeasuresWhatALeanBackupWrites(t *testing.T) {
	r := fakeHost(t, "studio")
	r.MysqlPath = filepath.Join(t.TempDir(), "mysql")
	script := "#!/bin/sh\ncase \"$*\" in\n*information_schema.tables*) printf '1024\\n';;\n*) printf 'studio_wp\\n';;\nesac\n"
	if err := os.WriteFile(r.MysqlPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(r.HomeRoot, "studio")
	if err := os.MkdirAll(filepath.Join(home, "imap", "studio.example", "sales", "Maildir", "cur"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "imap", "studio.example", "sales", "Maildir", "cur", "1"), []byte("message"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Under the home and not in a lean archive: restic reads it in place.
	if err := os.WriteFile(filepath.Join(home, "domains", "big"), make([]byte, 5000), 0o600); err != nil {
		t.Fatal(err)
	}
	// Nor is a sibling whose name begins with the mail directory's.
	if err := os.WriteFile(filepath.Join(home, "imap-old"), make([]byte, 900), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := r.Account(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	if info.SizeBytes != 6931 {
		t.Errorf("the account measures %d bytes, want 6931", info.SizeBytes)
	}
	// The databases and nothing else: the messages are read where they
	// lie now that the task line says the client knows what email_data
	// is, and the account's files never were in this archive. Measured
	// on server-182-54-236-143.da.direct, 2026-09-10: 15,124,712 bytes
	// for an account whose mail is 733,507,893 on disk.
	if info.LeanBytes != 1024 {
		t.Errorf("a lean backup is reserved %d bytes, want 1024", info.LeanBytes)
	}
}

// An account is measured for the room its backup needs, so what the
// backup will not take must not be counted. DirectAdmin's own backup
// leaves the account's backup directories out, which means they are in no
// archive Gniza ever stages -- and on a live server they are almost all
// of the account: admin's home on server-182-54-236-143.da.direct was
// 6,737,318,299 bytes, of which 6,732,830,003 was admin_backups. Counting
// them asked for 57.2 GiB of staging on a server with 16.5 GiB free, for
// a backup that would have written megabytes.
func TestAnAccountIsNotMeasuredByWhatItsBackupLeavesOut(t *testing.T) {
	r := fakeHost(t, "studio")
	r.MysqlPath = filepath.Join(t.TempDir(), "mysql")
	script := "#!/bin/sh\ncase \"$*\" in\n*information_schema.tables*) printf '0\\n';;\n*) printf 'studio_wp\\n';;\nesac\n"
	if err := os.WriteFile(r.MysqlPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(r.HomeRoot, "studio")
	for _, dir := range []string{"admin_backups", "user_backups", "backups", "tmp"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, dir, "archive"), make([]byte, 100000), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// What DirectAdmin does put in its archive, and Gniza leaves out of
	// the tree restic reads. Staging still has to hold it on the whole-
	// archive path, so it is counted.
	if err := os.MkdirAll(filepath.Join(home, "application_backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "application_backups", "wp.tar.gz"), make([]byte, 3000), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "domains", "site"), make([]byte, 5000), 0o600); err != nil {
		t.Fatal(err)
	}

	info, err := r.Account(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	if info.SizeBytes != 8000 {
		t.Errorf("the account measures %d bytes, want 8000: the four directories "+
			"DirectAdmin's own backup skips are in no archive Gniza stages", info.SizeBytes)
	}
}

// DirectAdmin's backup page sends database_data_aware=yes and
// email_data_aware=yes with every request, and its meaning is exact: a
// client that says so and leaves email_data out gets no messages, and a
// client that does not say so is taken for one written before the option
// existed and gets them anyway. Gniza never said so, and every "lean"
// archive it asked for carried the account's whole mailbox -- 732,924,695
// bytes of 1,281,932,189 on the validation host. Two flags took the
// archive from 310,915,651 bytes to 15,124,712.
func TestTheLeanTaskLineSaysItKnowsWhatEmailDataIs(t *testing.T) {
	task := backupTask("studio", "/tmp/x", true)
	for _, flag := range []string{"email_data_aware", "database_data_aware"} {
		if task.Get(flag) != "yes" {
			t.Errorf("%s is %q, want yes: without it DirectAdmin includes the data anyway", flag, task.Get(flag))
		}
	}
	for _, values := range task {
		for _, v := range values {
			if v == "email_data" {
				t.Error("email_data is selected, which is the whole mailbox compressed into the archive")
			}
		}
	}
	// A whole-account request is not a selection and says nothing about
	// options it did not use.
	if whole := backupTask("studio", "/tmp/x", false); whole.Has("what") || whole.Has("email_data_aware") {
		t.Errorf("a whole-account task carries selection flags: %v", whole)
	}
}

// The case a backup exists for: the account is gone -- deleted, or the
// server is being rebuilt -- and has to come back from the archive alone.
// DirectAdmin's own restore creates the account from the user.conf in the
// archive when the server does not have it. The guard here demanded an
// existing account to overwrite, so on 2026-09-11 a deleted drill account
// on the validation host could not be restored by the program whose job
// that is, with "restore requires explicit native/unrestricted overwrite
// of an existing account".
func TestARestoreOfAnAccountTheServerNoLongerHasCreatesIt(t *testing.T) {
	r := nativeHost(t)
	r.lookupUser = func(name string) (*user.User, error) {
		if name == "admin" {
			return user.Current()
		}
		return nil, user.UnknownUserError(name)
	}
	if err := os.RemoveAll(filepath.Join(r.DataDir, "studio")); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
	writeNativeArchive(t, archive, "studio")
	// What the agent sends for an account it could not look up: no
	// overwrite, because there is nothing to overwrite.
	transcript, err := r.Apply(t.Context(), archive, panel.ApplyOptions{})
	if err != nil {
		t.Fatalf("the account was not restored: %v\n%s", err, transcript)
	}
	data, err := os.ReadFile(os.Getenv("GNIZA_NATIVE_CAPTURE"))
	if err != nil {
		t.Fatal("DirectAdmin's restore was not run")
	}
	if task, _ := url.ParseQuery(string(data)); task.Get("action") != "restore" || task.Get("select0") != filepath.Base(archive) {
		t.Fatalf("wrong task: %s", data)
	}
	if _, err := os.Stat(filepath.Join(r.DataDir, "studio", "user.conf")); err != nil {
		t.Fatalf("the account is not on the server afterwards: %v", err)
	}
	// DirectAdmin reads the archive as the user it has just created,
	// whose group did not exist when the workspace was made, so the way
	// to the archive is open to pass through. On 2026-09-11 a 0710
	// workspace stopped the restore with "File does not exist or you
	// don't have access to file ... File being read as 'gzdrill0911'".
	if mode, _ := os.ReadFile(os.Getenv("GNIZA_NATIVE_CAPTURE") + ".mode"); string(mode) != "711" {
		t.Errorf("the workspace is mode %s, and the account DirectAdmin creates cannot reach the archive through it; want 711", mode)
	}
}

// An account that is on the server has a group, and the workspace is
// passable by that group alone.
func TestTheWorkspaceOfAnAccountTheServerHasIsPassableByItsGroupAlone(t *testing.T) {
	r := nativeHost(t)
	archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
	writeNativeArchive(t, archive, "studio")
	if _, err := r.Apply(t.Context(), archive, panel.ApplyOptions{Overwrite: true, Unrestricted: true}); err != nil {
		t.Fatal(err)
	}
	if mode, _ := os.ReadFile(os.Getenv("GNIZA_NATIVE_CAPTURE") + ".mode"); string(mode) != "710" {
		t.Errorf("the workspace is mode %s, want 710", mode)
	}
}

// An account that is on the server is only ever restored over on
// purpose: both the overwrite and the unrestricted acknowledgement, or
// nothing runs.
func TestAnAccountTheServerHasIsNotOverwrittenByAccident(t *testing.T) {
	r := nativeHost(t)
	archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
	writeNativeArchive(t, archive, "studio")
	if _, err := r.Apply(t.Context(), archive, panel.ApplyOptions{}); !errors.Is(err, ErrUnverified) {
		t.Fatalf("an existing account was restored over without being asked: %v", err)
	}
	if _, err := os.Stat(os.Getenv("GNIZA_NATIVE_CAPTURE")); !os.IsNotExist(err) {
		t.Fatal("DirectAdmin's restore was run")
	}
}

// DirectAdmin inherits the service's umask, 077, and every file it
// generates into an archive came out 0600 where its own backups give
// 0644 -- the zone file among them, which named then refused after a
// restore that created the account: "loading from master file
// /var/named/<domain>.db failed: permission denied", 2026-09-11.
func TestDirectAdminIsRunUnderTheUmaskItsOwnBackupsGet(t *testing.T) {
	r := nativeHost(t)
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
	writeNativeArchive(t, archive, "studio")
	if _, err := r.Apply(t.Context(), archive, panel.ApplyOptions{Overwrite: true, Unrestricted: true}); err != nil {
		t.Fatal(err)
	}
	if mask, _ := os.ReadFile(os.Getenv("GNIZA_NATIVE_CAPTURE") + ".umask"); string(mask) != "022" {
		t.Errorf("DirectAdmin ran under umask %s, want 022", mask)
	}
}

// A restore that created the account runs the server's post-hooks
// afterwards, and they outlive the task. They were taken for a detached
// writer and killed with the task, and the restore reported as failed
// after DirectAdmin had said "has been restored" -- Imunify's
// add-sudouser on the validation host, 2026-09-11. A task that said it
// finished is given time to be rid of them.
func TestAFinishedTaskIsGivenTimeForItsPostHooks(t *testing.T) {
	r := nativeHost(t)
	t.Setenv("GNIZA_NATIVE_SCENARIO", "post-hook")
	archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
	writeNativeArchive(t, archive, "studio")
	if transcript, err := r.Apply(t.Context(), archive, panel.ApplyOptions{Overwrite: true, Unrestricted: true}); err != nil {
		t.Fatalf("a finished restore with a post-hook still running was failed: %v\n%s", err, transcript)
	}
}

// And one that did not say it finished is not.
func TestADetachedWriterIsStillNotACompletion(t *testing.T) {
	r := nativeHost(t)
	t.Setenv("GNIZA_NATIVE_SCENARIO", "detached-writer")
	archive := filepath.Join(t.TempDir(), "user.admin.studio.tar.zst")
	writeNativeArchive(t, archive, "studio")
	// no-completion prints no "finished task"; detached-writer prints it,
	// so the case here is the writer outliving a task that never finished.
	t.Setenv("GNIZA_NATIVE_SCENARIO", "no-completion")
	t.Setenv("GNIZA_NATIVE_LINGER", "1")
	if _, err := r.Apply(t.Context(), archive, panel.ApplyOptions{Overwrite: true, Unrestricted: true}); err == nil || !strings.Contains(err.Error(), "left running") {
		t.Fatalf("a task that never finished and left a writer behind was accepted: %v", err)
	}
}

// An administrator can tell DirectAdmin to leave the home directory or the
// websites out of every backup. The archive still carries the account's
// identity, so it would be stored -- and restored -- as the whole account.
func TestAWholeAccountBackupIsRefusedWhenDirectAdminLeavesPartOut(t *testing.T) {
	conf := func(body string) string {
		path := filepath.Join(t.TempDir(), "directadmin.conf")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, refused := range []string{"skip_hometargz_in_backups", "skip_domains_in_backups"} {
		err := wholeArchiveSkips(conf("servername=da.test\n" + refused + "=1\n"))
		if err == nil || !strings.Contains(err.Error(), refused+"=1") {
			t.Errorf("%s=1 did not refuse the backup by name: %v", refused, err)
		}
	}
	for name, path := range map[string]string{
		"switched off": conf("skip_hometargz_in_backups=0\nskip_domains_in_backups=0\n"),
		"not there":    conf("servername=da.test\n"),
		// What cannot be read is DirectAdmin's default, and must not cost a backup.
		"unreadable": filepath.Join(t.TempDir(), "missing.conf"),
	} {
		if err := wholeArchiveSkips(path); err != nil {
			t.Errorf("a configuration that is %s refused the backup: %v", name, err)
		}
	}

	r := nativeHost(t)
	r.ConfPath = conf("skip_hometargz_in_backups=1\n")
	_, err := r.Stage(t.Context(), panel.StageRequest{Account: panel.AccountInfo{User: "studio"},
		StagingDir: privateStaging(t), Mode: pkgacct.ModeMonolithic})
	if err == nil || !strings.Contains(err.Error(), "skip_hometargz_in_backups=1") {
		t.Errorf("a whole-account backup was taken on a server that leaves the home out: %v", err)
	}
}
