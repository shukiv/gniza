package sqldump

import "testing"

func TestADumpIsTriedAgainOnlyWhenMySQLSaysSo(t *testing.T) {
	for said, want := range map[string]bool{
		// What DirectAdmin passed on from .58 on 2026-11-09.
		"mysqldump: Error 1412: Table definition has changed, please retry transaction " +
			"when dumping table `wp_wffilemods` at row: 0": true,
		"mysqldump: Couldn't execute 'SHOW CREATE TABLE `wp_options`': Deadlock found when " +
			"trying to get lock; try restarting transaction (1213)": true,
		"mysqldump: Got error: 1213: Deadlock found when trying to get lock; try restarting " +
			"transaction when using LOCK TABLES": true,
		// A crashed server reads the same, and a second read crashes it again.
		"mysqldump: Couldn't execute 'SELECT * FROM `qssq_sbi_feed_caches`': " +
			"Lost connection to MySQL server during query (2013)": false,
		"mysqldump: Error 2013: Lost connection to MySQL server during query " +
			"when dumping table `t` at row: 12": false,
		"mysqldump: Got error: 1146: Table 'c1_wp.x' doesn't exist when using LOCK TABLES": false,
		"cpanel: mysqldump c1_wp: exit status 2":                                           false,
		"mysqldump: Error 14120: not a real code":                                          false,
	} {
		if got := SaysTryAgain(said); got != want {
			t.Errorf("SaysTryAgain(%q) = %v, want %v", said, got, want)
		}
	}
}
