package cpanel

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/shukiv/gniza/internal/panel"
	"github.com/shukiv/gniza/internal/pkgacct"
)

// selectiveMysqldump fails for one named database and works for every
// other, which is what a single corrupt table looks like from here.
func selectiveMysqldump(t *testing.T, bad, stderr string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mysqldump")
	script := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = ` + shellQuote(bad) + ` ]; then
    printf '%s\n' ` + shellQuote(stderr) + ` >&2
    exit 2
  fi
done
echo "-- dump of $*"
`
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestOneBadDatabaseDoesNotCostTheAccountItsBackup.
//
// An account on a live server had 47 databases and one corrupt table in
// one of them. Staging returned on the first failed dump, so that account
// had no backup at all for a week -- not its home directory, not the other
// 46 databases. One table is not a reason to store nothing.
//
// What must not happen instead is a quiet hole: the dump that failed is
// removed rather than left as an empty file that would restore as a
// database with no tables, and the payload says what is missing.
func TestOneBadDatabaseDoesNotCostTheAccountItsBackup(t *testing.T) {
	const said = "mysqldump: Couldn't execute 'SELECT * FROM `qssq_sbi_feed_caches`': " +
		"Lost connection to MySQL server during query (2013)"
	host := newFakeHost(t, "customer1")
	host.MysqldumpPath = selectiveMysqldump(t, "customer1_broken", said)
	host.MysqlPath = fakeMysqldump(t, "", 0)

	dir := t.TempDir()
	databases := filepath.Join(dir, "databases")
	payload := pkgacct.Payload{DumpPaths: map[string]string{
		"customer1_wp":     filepath.Join(databases, "customer1_wp.sql"),
		"customer1_broken": filepath.Join(databases, "customer1_broken.sql"),
		"customer1_shop":   filepath.Join(databases, "customer1_shop.sql"),
	}}

	missing, err := host.dumpDatabases(context.Background(),
		panel.StageRequest{StagingDir: dir, Account: panel.AccountInfo{User: "customer1"}}, payload)
	if err != nil {
		t.Fatalf("one bad database failed the whole account: %v", err)
	}

	for _, good := range []string{"customer1_wp.sql", "customer1_shop.sql"} {
		info, statErr := os.Stat(filepath.Join(databases, good))
		if statErr != nil || info.Size() == 0 {
			t.Errorf("%s was not dumped: %v", good, statErr)
		}
	}
	if _, statErr := os.Stat(filepath.Join(databases, "customer1_broken.sql")); !os.IsNotExist(statErr) {
		t.Error("the failed dump was left behind, where it would restore as an empty database")
	}

	if len(missing) != 1 {
		t.Fatalf("the payload reports %d omissions, want 1: %v", len(missing), missing)
	}
	if !strings.Contains(missing[0].What, "customer1_broken") {
		t.Errorf("the omission does not name the database: %q", missing[0].What)
	}
	if !strings.Contains(missing[0].Why, "2013") {
		t.Errorf("the omission does not say what mysqldump said: %q", missing[0].Why)
	}
}

// flakyMysqldump fails the first fails data dumps of one named database
// with what it is told mysqldump said, then dumps it, and counts every
// data dump of that database in the returned file. The dump of the
// database's definition (--no-data) is not counted and always passes.
func flakyMysqldump(t *testing.T, bad, stderr string, fails int) (path, attempts string) {
	t.Helper()
	dir := t.TempDir()
	path, attempts = filepath.Join(dir, "mysqldump"), filepath.Join(dir, "attempts")
	script := `#!/bin/sh
case " $* " in *" --single-transaction "*) ;; *) echo "-- definition"; exit 0 ;; esac
for arg in "$@"; do
  if [ "$arg" = ` + shellQuote(bad) + ` ]; then
    n=$(( $(cat ` + shellQuote(attempts) + ` 2>/dev/null || echo 0) + 1 ))
    echo "$n" > ` + shellQuote(attempts) + `
    if [ "$n" -le ` + strconv.Itoa(fails) + ` ]; then
      printf '%s\n' ` + shellQuote(stderr) + ` >&2
      exit 2
    fi
  fi
done
echo "-- dump of $*"
`
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, attempts
}

// dumpFlaky dumps customer1_wp through a mysqldump that fails it as told,
// with a database server that answers, and returns what was left out and
// how many times the database was dumped.
func dumpFlaky(t *testing.T, stderr string, fails int) ([]pkgacct.Omission, string, int) {
	t.Helper()
	host := newFakeHost(t, "customer1")
	mysqldump, attempts := flakyMysqldump(t, "customer1_wp", stderr, fails)
	host.MysqldumpPath = mysqldump
	host.MysqlPath = fakeMysqldump(t, "", 0)
	dir := t.TempDir()
	dump := filepath.Join(dir, "databases", "customer1_wp.sql")
	missing, err := host.dumpDatabases(context.Background(),
		panel.StageRequest{StagingDir: dir, Account: panel.AccountInfo{User: "customer1"}},
		pkgacct.Payload{DumpPaths: map[string]string{"customer1_wp": dump}})
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	said, _ := os.ReadFile(attempts)
	n, _ := strconv.Atoi(strings.TrimSpace(string(said)))
	return missing, dump, n
}

// What .58 met on 2026-11-09, through DirectAdmin: a security plugin
// emptied its scan table while it was dumped.
const tableRedefined = "mysqldump: Error 1412: Table definition has changed, please retry " +
	"transaction when dumping table `wp_wffilemods` at row: 0"

func TestADatabaseThatChangedUnderItsDumpIsDumpedAgain(t *testing.T) {
	missing, dump, attempts := dumpFlaky(t, tableRedefined, 1)
	if attempts != 2 {
		t.Fatalf("dumped %d times, want a second attempt", attempts)
	}
	if len(missing) != 0 {
		t.Errorf("the second dump passed and the database is still left out: %v", missing)
	}
	if info, err := os.Stat(dump); err != nil || info.Size() == 0 {
		t.Errorf("the second dump was not kept: %v", err)
	}
}

func TestADatabaseThatDeadlocksTwiceIsLeftOutSayingBoth(t *testing.T) {
	const deadlock = "mysqldump: Couldn't execute 'SHOW CREATE TABLE `wp_options`': Deadlock " +
		"found when trying to get lock; try restarting transaction (1213)"
	missing, _, attempts := dumpFlaky(t, deadlock, 2)
	if attempts != 2 {
		t.Fatalf("dumped %d times, want exactly two", attempts)
	}
	if len(missing) != 1 || !strings.Contains(missing[0].Why, "failed twice") ||
		strings.Count(missing[0].Why, "(1213)") != 2 {
		t.Errorf("the omission does not say both attempts failed: %v", missing)
	}
}

// A lost connection is also how a corrupt table that takes the server down
// reads. When the server answers again, the table that crashed it is not
// read a second time.
func TestALostConnectionIsNotDumpedAgainWhileTheServerAnswers(t *testing.T) {
	const lost = "mysqldump: Couldn't execute 'SELECT * FROM `wp_posts`': " +
		"Lost connection to MySQL server during query (2013)"
	missing, _, attempts := dumpFlaky(t, lost, 1)
	if attempts != 1 {
		t.Fatalf("dumped %d times; a lost connection with the server up is not tried again", attempts)
	}
	if len(missing) != 1 {
		t.Errorf("the failed database is not reported: %v", missing)
	}
}
