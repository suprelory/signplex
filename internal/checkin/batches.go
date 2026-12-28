package checkin

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"signplex/internal/diagnostics"
	"signplex/internal/secret"
)

const (
	// Finished batches stay readable long enough for an open dialog to show the result.
	batchRetention = 30 * time.Minute
	maxBatches     = 200
)

// BatchStatus is the progress of a manual batch. While it runs, accounts it has
// not finished yet show their in-progress state, or pending when queued.
type BatchStatus struct {
	Batch
	ID      string `json:"batch_id"`
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

func inFlight(state string) bool {
	return state == "pending" || state == "checking" || state == "submitting" || state == "verifying"
}

// Batches runs manual check-ins outside the request that started them. Progress
// is kept in memory only. The runs are durable, and after a restart the
// scheduler resumes any run that was still in progress.
type Batches struct {
	ctx  context.Context
	wg   sync.WaitGroup
	mu   sync.Mutex
	jobs map[string]*batchJob
}

type batchJob struct {
	ids      []int64
	results  map[int64]Run
	running  bool
	failed   bool
	finished time.Time
}

// NewBatches creates a registry whose batches stop when ctx is cancelled.
func NewBatches(ctx context.Context) *Batches {
	return &Batches{ctx: ctx, jobs: map[string]*batchJob{}}
}

// Wait blocks until every started batch has stopped.
func (b *Batches) Wait() { b.wg.Wait() }

// add stores a new batch. At the size limit it drops the oldest finished
// batches first; running batches are always kept.
func (b *Batches) add(id string, job *batchJob, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	finished := b.expire(now)
	if extra := len(b.jobs) - maxBatches + 1; extra > 0 {
		sort.Slice(finished, func(i, j int) bool { return b.jobs[finished[i]].finished.Before(b.jobs[finished[j]].finished) })
		for _, old := range finished[:min(extra, len(finished))] {
			delete(b.jobs, old)
		}
	}
	b.jobs[id] = job
}

func (b *Batches) lookup(id string, now time.Time) *batchJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expire(now)
	return b.jobs[id]
}

// expire drops finished batches past the retention period and returns the IDs
// of the finished batches it kept. The caller holds b.mu.
func (b *Batches) expire(now time.Time) (finished []string) {
	for id, job := range b.jobs {
		switch {
		case job.running:
		case now.Sub(job.finished) > batchRetention:
			delete(b.jobs, id)
		default:
			finished = append(finished, id)
		}
	}
	return finished
}

// Start registers today's runs for one site or account and returns before they
// are processed. Validation errors, such as a paused site, are returned directly.
func (w Runner) Start(ctx context.Context, siteID, accountID string) (BatchStatus, error) {
	if (siteID == "") == (accountID == "") {
		return BatchStatus{}, errors.New("请选择一个执行范围：站点或账号")
	}
	if w.Batches == nil {
		return BatchStatus{}, errors.New("后台签到未启用")
	}
	items, err := w.manual(ctx, siteID, accountID)
	if err != nil {
		return BatchStatus{}, err
	}
	id := secret.ID()
	job := &batchJob{results: make(map[int64]Run, len(items)), running: len(items) > 0, finished: w.Now()}
	for _, i := range items {
		job.ids = append(job.ids, i.id)
	}
	sort.Slice(job.ids, func(i, j int) bool { return job.ids[i] < job.ids[j] })
	w.Batches.add(id, job, w.Now())
	if job.running {
		w.Batches.wg.Add(1)
		go func() {
			defer w.Batches.wg.Done()
			w.runBatch(w.Batches.ctx, id, job, items)
		}()
	}
	return w.batchStatus(ctx, id, job)
}

// BatchStatus reads a batch started by this process. Unknown or expired IDs
// return sql.ErrNoRows.
func (w Runner) BatchStatus(ctx context.Context, id string) (BatchStatus, error) {
	if w.Batches == nil {
		return BatchStatus{}, sql.ErrNoRows
	}
	job := w.Batches.lookup(id, w.Now())
	if job == nil {
		return BatchStatus{}, sql.ErrNoRows
	}
	return w.batchStatus(ctx, id, job)
}

func (w Runner) runBatch(ctx context.Context, id string, job *batchJob, items []item) {
	b := w.Batches
	runs, err := w.processItems(ctx, items, "manual", func(r Run) {
		b.mu.Lock()
		job.results[r.ID] = r
		b.mu.Unlock()
	})
	err = errors.Join(err, w.markFirstPass(ctx, items))
	w.priceHistoricalRewards(ctx, runs)
	b.mu.Lock()
	for _, r := range runs {
		job.results[r.ID] = r
	}
	job.running, job.failed, job.finished = false, err != nil, w.Now()
	b.mu.Unlock()
	if err != nil && ctx.Err() == nil && w.Logger != nil {
		w.Logger.ErrorContext(ctx, "manual check-in batch failed", "batch_id", id, "accounts", len(items), diagnostics.Error(err))
	}
}

func (w Runner) batchStatus(ctx context.Context, id string, job *batchJob) (BatchStatus, error) {
	b := w.Batches
	b.mu.Lock()
	running, failed := job.running, job.failed
	runs := make([]Run, len(job.ids))
	pending := map[int64]int{}
	for i, runID := range job.ids {
		if r, ok := job.results[runID]; ok {
			runs[i] = r
		} else {
			pending[runID] = i
		}
	}
	b.mu.Unlock()
	if len(pending) > 0 {
		ids := make([]any, 0, len(pending))
		for runID := range pending {
			ids = append(ids, runID)
		}
		live, err := readHistoryRows(ctx, w.Reader(), " WHERE r.id IN (?"+strings.Repeat(",?", len(ids)-1)+")", ids)
		if err != nil {
			return BatchStatus{}, err
		}
		for _, r := range live {
			if running && !r.Complete() && !inFlight(r.State) {
				// The stored result is from an earlier attempt that this batch is about to repeat.
				r.State, r.Reason, r.Challenge, r.NextTry = "pending", "", "", nil
			}
			runs[pending[r.ID]] = r
		}
	}
	// A run disappears when its account is deleted during the batch.
	present := runs[:0]
	for _, r := range runs {
		if r.ID != 0 {
			present = append(present, r)
		}
	}
	status := BatchStatus{Batch: summarize(present), ID: id, Running: running}
	if failed {
		status.Error = "部分账号未能完成签到，可在服务日志中按批次 ID " + id + " 查看原因"
	}
	return status, nil
}
