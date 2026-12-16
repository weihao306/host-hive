package files

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"
)

type testJob struct {
	mu      sync.Mutex
	ran     bool
	expired bool
}

func newTestRegistry(limit int, drop func(*testJob)) *jobRegistry[testJob] {
	return newJobRegistry[testJob](time.Hour, limit, func(job *testJob, _ time.Time) bool {
		job.mu.Lock()
		defer job.mu.Unlock()
		return job.expired
	}, drop)
}

func waitFor(t *testing.T, cond func() bool, message string) {
	t.Helper()
	for range 200 {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(message)
}

func TestJobRegistryRunsRegisteredWork(t *testing.T) {
	store := newTestRegistry(0, nil)
	if err := store.ensure(); err != nil {
		t.Fatal(err)
	}
	job := &testJob{}
	if err := store.start("job-1", job, func() {
		job.mu.Lock()
		job.ran = true
		job.mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	if store.get("job-1") != job {
		t.Fatal("job not registered")
	}
	if store.get("missing") != nil {
		t.Fatal("unexpected job for unknown id")
	}
	waitFor(t, func() bool {
		job.mu.Lock()
		defer job.mu.Unlock()
		return job.ran
	}, "registered work did not run")
}

func TestJobRegistryEnforcesLimitAndClosedState(t *testing.T) {
	store := newTestRegistry(1, nil)
	if err := store.start("one", &testJob{}, func() {}); err != nil {
		t.Fatal(err)
	}
	err := store.start("two", &testJob{}, func() {})
	if !errors.Is(err, errJobLimit) {
		t.Fatalf("limit error=%v want errJobLimit", err)
	}
	if store.get("two") != nil {
		t.Fatal("rejected job was registered")
	}
	registered := store.get("one")
	got := store.close()
	if len(got) != 1 || got[0] != registered {
		// close 返回仍在登记中的作业，之后表为空。
		t.Fatalf("close returned %d jobs", len(got))
	}
	if store.get("one") != nil {
		t.Fatal("closed registry still indexes jobs")
	}
	if err := store.ensure(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("ensure after close=%v want os.ErrClosed", err)
	}
	if err := store.start("three", &testJob{}, func() {}); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("start after close=%v want os.ErrClosed", err)
	}
	store.wait()
}

func TestJobRegistrySweepsExpiredJobsAndCallsDrop(t *testing.T) {
	var dropped []string
	var mu sync.Mutex
	store := newTestRegistry(0, func(job *testJob) {
		mu.Lock()
		dropped = append(dropped, "dropped")
		mu.Unlock()
	})
	keep := &testJob{}
	expiring := &testJob{expired: true}
	if err := store.start("keep", keep, func() {}); err != nil {
		t.Fatal(err)
	}
	if err := store.start("drop", expiring, func() {}); err != nil {
		t.Fatal(err)
	}
	store.sweep(time.Now())
	if store.get("keep") != keep {
		t.Fatal("non-expired job was removed")
	}
	if store.get("drop") != nil {
		t.Fatal("expired job was not removed")
	}
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(dropped) == 1
	}, "expired job drop was not called")
}

func TestJobRegistrySweeperRunsFromTicker(t *testing.T) {
	store := newJobRegistry[testJob](10*time.Millisecond, 0, func(job *testJob, _ time.Time) bool {
		job.mu.Lock()
		defer job.mu.Unlock()
		return job.expired
	}, nil)
	if err := store.ensure(); err != nil {
		t.Fatal(err)
	}
	job := &testJob{}
	if err := store.start("sweep-me", job, func() {}); err != nil {
		t.Fatal(err)
	}
	job.mu.Lock()
	job.expired = true
	job.mu.Unlock()
	waitFor(t, func() bool { return store.get("sweep-me") == nil }, "ticker sweep did not remove the job")
	store.close()
	store.wait()
}

func TestJobRegistryCloseWaitsForRunningWork(t *testing.T) {
	store := newTestRegistry(0, nil)
	job := &testJob{}
	finished := make(chan struct{})
	if err := store.start("slow", job, func() {
		time.Sleep(50 * time.Millisecond)
		job.mu.Lock()
		job.ran = true
		job.mu.Unlock()
		close(finished)
	}); err != nil {
		t.Fatal(err)
	}
	jobs := store.close()
	if len(jobs) != 1 {
		t.Fatalf("close returned %d jobs", len(jobs))
	}
	store.wait()
	select {
	case <-finished:
	default:
		t.Fatal("wait returned before the job finished")
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	if !job.ran {
		t.Fatal("job did not run to completion")
	}
}
