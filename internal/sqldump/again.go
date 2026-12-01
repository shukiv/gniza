package sqldump

import "regexp"

// tryAgain finds the two MySQL errors whose own words tell the client to
// try again -- a table redefined while it was read (1412, "please retry
// transaction") and a deadlock (1213, "try restarting transaction") -- in
// each way mysqldump and mariadb-dump print one: "Error 1412: ..." for a
// table being dumped, "...: <message> (1213)" for a statement that
// failed, "Got error: 1213: ..." for one that failed before the dump.
//
// A lost connection (2013) is not one of them. It is also what a corrupt
// table that takes the server down looks like from here, and reading that
// table again takes the server down again.
var tryAgain = regexp.MustCompile(`(?:\bError:? |\bGot error: |\()(?:1412|1213)\b`)

// SaysTryAgain reports whether a failed dump is one MySQL itself says to
// try again.
func SaysTryAgain(said string) bool {
	return tryAgain.MatchString(said)
}
