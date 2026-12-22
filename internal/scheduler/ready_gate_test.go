package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// gatedLauncher holds back the tasks in waiting, the way a remote launcher
// holds a run whose upstreams runq must see succeed first.
type gatedLauncher struct {
	fakeRemoteLauncher
	waiting map[string]bool
}

func (g *gatedLauncher) Ready(t *Task) (bool, string) {
	if g.waiting[t.ID] {
		return false, "等 runq：上游 tk-up 还没交给调度器"
	}
	return true, ""
}

// A run waiting for its upstreams must not hold up the queue behind it.
func TestTickSkipsTasksTheGateHoldsBack(t *testing.T) {
	gl := &gatedLauncher{waiting: map[string]bool{"t-down": true}}
	q := NewQueue()
	st := testStore(t)
	s := New(DefaultConfig(), q, testPool(1), gl, st, testLogger())
	for _, id := range []string{"t-down", "t-other"} {
		task := &Task{ID: id, JobID: "j-" + id, ProjectName: "test", Command: "true", GPUsNeeded: 1}
		seedJob(t, st, task.JobID, "test", 1)
		seedTask(t, st, task)
		q.Push(task)
	}
	s.tick()
	s.wg.Wait()
	if got := gl.launchedIDs(); len(got) != 1 || got[0] != "t-other" {
		t.Fatalf("launched %v, want only t-other", got)
	}
	if q.StatusOf("t-down") != StatusPending {
		t.Fatalf("held task left pending: %s", q.StatusOf("t-down"))
	}
}

// A launch that turns out to wait goes back to pending with the reason as
// its note, spends no retry and frees its slot.
func TestWaitingLaunchReturnsToPendingWithItsReason(t *testing.T) {
	fl := &fakeRemoteLauncher{launchErr: fmt.Errorf("%w", waitingErr("等 runq：上游 tk-a 还没交给调度器"))}
	s, q, _ := newKillRaceHarness(t, fl)
	task := seedRunningTask(t, s, q, "t-wait")
	s.launchAsync(task)
	if q.StatusOf(task.ID) != StatusPending {
		t.Fatalf("queue status %s, want pending", q.StatusOf(task.ID))
	}
	if s.slots.FreeCount() != 1 {
		t.Fatal("a waiting task kept its submission slot")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	row, err := s.store.GetRun(ctx, task.ID)
	if err != nil || row.Status != "pending" || row.FailureDetail != "等 runq：上游 tk-a 还没交给调度器" {
		t.Fatalf("row %+v err %v", row, err)
	}
}

type waitingErr string

func (e waitingErr) Error() string        { return string(e) }
func (e waitingErr) Is(target error) bool { return target == ErrLaunchWaiting }

// Every dispatch clears the note of the last attempt, so a second identical
// failure must write it again, not count it as already said.
func TestRepeatedTransientFailureKeepsItsNote(t *testing.T) {
	fl := &fakeRemoteLauncher{launchErr: fmt.Errorf("%w: dial tcp: timeout", ErrLaunchTransient)}
	q, st := NewQueue(), testStore(t)
	s := New(DefaultConfig(), q, testPool(1), fl, st, testLogger())
	task := &Task{ID: "t-1", JobID: "j-1", ProjectName: "test", Command: "true", GPUsNeeded: 1}
	seedJob(t, st, task.JobID, "test", 1)
	seedTask(t, st, task)
	q.Push(task)
	for i := 1; i <= 3; i++ {
		s.tick()
		s.wg.Wait()
		row, err := st.GetRun(context.Background(), task.ID)
		if err != nil || row.Status != "pending" || !strings.Contains(row.FailureDetail, "dial tcp") {
			t.Fatalf("after attempt %d: %s %q %v", i, row.Status, row.FailureDetail, err)
		}
	}
}
