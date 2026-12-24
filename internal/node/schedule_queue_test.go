package node_test

import (
	"context"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/shukiv/gniza/internal/nodestore"
)

// TestASecondScheduleDueTogetherQueuesBehindTheFirst: an hourly database
// run and the nightly full one fell due in the same minute. The second
// queued nothing for the accounts the first had queued, and the nightly
// full backup never ran, with only a log line to say so.
func TestASecondScheduleDueTogetherQueuesBehindTheFirst(t *testing.T) {
	jer, _ := time.LoadLocation("Asia/Jerusalem")
	engine, store, repo := rehearsingEngine(t, "customer1")
	hourly, _ := store.PutPolicy(nodestore.Policy{Name: "A hourly", ScheduleCron: "0 * * * *", Enabled: true, RepositoryIDs: []string{repo.ID}})
	nightly, _ := store.PutPolicy(nodestore.Policy{Name: "B nightly", ScheduleCron: "0 2 * * *", Enabled: true, RepositoryIDs: []string{repo.ID}})

	now := time.Date(2026, 12, 1, 2, 0, 6, 0, jer)
	for range 2 { // a second look in the same minute queues nothing more
		if _, err := engine.Schedule(context.Background(), now); err != nil {
			t.Fatal(err)
		}
		now = now.Add(15 * time.Second)
	}
	jobs, _ := store.Jobs(0)
	per := map[string]int{}
	for _, j := range jobs {
		if j.Account == "customer1" {
			per[j.PolicyID]++
		}
	}
	if per[hourly.ID] != 1 || per[nightly.ID] != 1 {
		t.Fatalf("queued for customer1: hourly %d, nightly %d; want one of each", per[hourly.ID], per[nightly.ID])
	}
}

// TestAFiringDuringALongRunIsNotLost: the policies are looked at between
// runs, so a 02:30 schedule behind a nightly run that drained until 04:45
// was older than the catch-up window by the next look and never ran. It
// runs once when the queue lets the scheduler look again, not once per
// firing missed.
func TestAFiringDuringALongRunIsNotLost(t *testing.T) {
	jer, _ := time.LoadLocation("Asia/Jerusalem")
	engine, store, repo := rehearsingEngine(t, "customer1")
	first, _ := store.PutPolicy(nodestore.Policy{Name: "A nightly", ScheduleCron: "0 2 * * *", Enabled: true, RepositoryIDs: []string{repo.ID}})
	second, _ := store.PutPolicy(nodestore.Policy{Name: "B second", ScheduleCron: "30 2 * * *", Enabled: true, RepositoryIDs: []string{repo.ID}, Accounts: []string{"other"}})

	fires := map[string]int{}
	seen := map[string]time.Time{}
	tick := func(now time.Time) {
		t.Helper()
		if _, err := engine.Schedule(context.Background(), now); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{first.ID, second.ID} {
			policy, _ := store.Policy(id)
			if policy.LastRunAt != nil && !policy.LastRunAt.Equal(seen[id]) {
				seen[id] = *policy.LastRunAt
				fires[policy.Name]++
			}
		}
	}
	day := time.Date(2026, 12, 1, 0, 0, 6, 0, jer)
	for d := range 3 {
		base := day.AddDate(0, 0, d)
		// Looked at every minute until 02:00; then the worker is inside
		// the nightly run for 2h45m and nothing looks; then it resumes.
		for now := base; now.Before(base.Add(2*time.Hour + time.Minute)); now = now.Add(time.Minute) {
			tick(now)
		}
		for now := base.Add(4*time.Hour + 45*time.Minute); now.Before(base.Add(24 * time.Hour)); now = now.Add(time.Minute) {
			tick(now)
		}
	}
	if fires["A nightly"] != 3 || fires["B second"] != 3 {
		t.Fatalf("fires over three nights = %v, want each schedule three times", fires)
	}
}
