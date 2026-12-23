package workspace

import (
	"crypto/rand"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

// Use an independent, bounded cache for asynchronous interactive reads. No
// paths or bytes from cat/tail enter the durable task queue. Claiming work
// never holds this mutex over PostgreSQL, SSH or an HTTP response.
type readQueue struct {
	mu   sync.Mutex
	jobs map[string]*readJob
}

type readJob struct {
	owner, lease string
	task         runner.ResultTask
}

// Even an abandoned tab or a dead Runner has a bounded memory footprint.
// These are transport cache limits, not user session or operation deadlines.
const (
	maxCachedReads  = 128
	maxPendingReads = 32
)

func (q *readQueue) prune(now time.Time) {
	for id, job := range q.jobs {
		if now.Sub(job.task.Updated) > time.Minute {
			delete(q.jobs, id)
		}
	}
}

func (q *readQueue) enqueue(uid, rid string, run runner.Run, req runner.FileRequest) (runner.ResultTask, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	q.prune(now)
	pending := 0
	var oldest *readJob
	for _, job := range q.jobs {
		if job.task.State == "done" || job.task.State == "failed" {
			if oldest == nil || job.task.Updated.Before(oldest.task.Updated) {
				oldest = job
			}
		} else if job.owner == uid {
			pending++
		}
	}
	if pending >= maxPendingReads || len(q.jobs) >= maxCachedReads && oldest == nil {
		return runner.ResultTask{}, errResultBusy
	}
	if len(q.jobs) >= maxCachedReads {
		delete(q.jobs, oldest.task.ID)
	}
	if q.jobs == nil {
		q.jobs = make(map[string]*readJob)
	}
	var key [16]byte
	rand.Read(key[:])
	key[6] = (key[6] & 0x0f) | 0x40
	key[8] = (key[8] & 0x3f) | 0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", key[:4], key[4:6], key[6:8], key[8:10], key[10:])
	task := runner.ResultTask{ID: id, RunID: run.ID, Request: req, State: "queued", Created: now, Updated: now}
	claim := task
	claim.Run = &run
	q.jobs[id] = &readJob{owner: uid, lease: rid, task: claim}
	return task, nil
}

func (q *readQueue) get(uid, id string) (runner.ResultTask, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.prune(time.Now())
	if job := q.jobs[id]; job != nil && job.owner == uid {
		task := job.task
		task.Run = nil
		return task, true
	}
	return runner.ResultTask{}, false
}

// Only the Runner that claimed the read may deliver it. A delayed response
// after a lease change or cache eviction must not affect any durable transfer.
func (q *readQueue) poll(uid, rid string, p runner.ResultPoll) []runner.ResultTask {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	q.prune(now)
	for _, u := range p.Updates {
		job := q.jobs[u.ID]
		if job == nil || job.owner != uid || job.lease != rid || job.task.State != "running" || u.Version != "" {
			continue
		}
		t := &job.task
		t.Updated = now
		if u.State != "running" {
			t.State, t.Result, t.Error, t.Run = u.State, u.Result, u.Error, nil
		}
	}
	var tasks []runner.ResultTask
	// Reissue the oldest claim first when its response was lost.
	jobs := slices.Collect(maps.Values(q.jobs))
	slices.SortFunc(jobs, func(a, b *readJob) int { return a.task.Created.Compare(b.task.Created) })
	for _, job := range jobs {
		t := &job.task
		if job.owner != uid || t.Run == nil {
			continue
		}
		if job.lease != rid {
			t.Run, t.State, t.Error, t.Updated = nil, "failed", "Runner 已更换，请重新读取", now
			continue
		}
		if slices.Contains(p.Active, t.ID) {
			t.Updated = now
		} else if len(tasks) < p.ReadSlots {
			t.State, t.Updated = "running", now
			tasks = append(tasks, *t)
		}
	}
	return tasks
}
