package serverkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

// Persistence strategies. They mirror the LocalStack SNAPSHOT_SAVE_STRATEGY
// matrix so users moving over find the same knobs.
const (
	// StrategyScheduled saves on a background ticker whenever state changed
	// since the last save, plus a final save on shutdown. The default.
	StrategyScheduled = "scheduled"
	// StrategyOnRequest saves shortly after mutations settle (trailing-edge
	// coalesce) but at least once per max-wait cap under sustained writes, plus
	// a final save on shutdown.
	StrategyOnRequest = "on-request"
	// StrategyOnShutdown keeps the historical behavior: save only on graceful
	// shutdown.
	StrategyOnShutdown = "on-shutdown"
	// StrategyManual never saves automatically; only the admin snapshot
	// endpoint does. It does NOT save on shutdown either.
	StrategyManual = "manual"

	// DefaultPersistStrategy is the strategy used when --persist is on but no
	// strategy is chosen. Both entrypoints default to it, so they never drift.
	DefaultPersistStrategy = StrategyScheduled
	// DefaultPersistInterval is the scheduled ticker cadence when none is given.
	DefaultPersistInterval = 15 * time.Second

	// defaultOnRequestMaxWait bounds how long on-request will coalesce a
	// continuous write stream before forcing a save, so a sustained mutation
	// loop still flushes (a pure trailing-edge debounce never would).
	defaultOnRequestMaxWait = 1 * time.Second
	// defaultOnRequestDebounce is the quiet window on-request waits for after
	// the last mutation before saving, capped by defaultOnRequestMaxWait.
	defaultOnRequestDebounce = 50 * time.Millisecond
	// defaultOnRequestRetry is when on-request tries again after a save that did
	// not happen, if no request comes first.
	defaultOnRequestRetry = 5 * time.Second

	// While saves are skipped for this many periods, but at least
	// minSkipAlarm, health turns bad (owner decision 5).
	skipAlarmPeriods = 3
	minSkipAlarm     = 30 * time.Second

	// finalSaveRetry is the wait between two tries of the save on stop.
	finalSaveRetry = 50 * time.Millisecond
)

// The health fields of the saves (owner decision 5).
const (
	healthSkippedSaves = "skippedSaves"
	healthStateFile    = "stateFile"
	healthError        = "error"
)

// errFinalSave means the save on stop failed, so the state file does not hold
// the last changes.
var errFinalSave = errors.New("state not saved on stop to state file")

// saveFunc performs one whole-emulator snapshot to the state file. includeAssets
// controls whether object bodies are written. It is injected so tests can
// substitute a deterministic save.
type saveFunc func(ctx context.Context, includeAssets bool) error

// flusher is the single owner of every automatic persistence save. It runs a
// background loop (scheduled ticker or on-request coalescer), guarantees at most
// one save is in flight at a time (single-flight), and performs the one
// deterministic final save on Stop so no earlier save can rename over it. A
// flusher exists only when --persist is set; when nil, every method call site
// short-circuits.
type flusher struct {
	strategy string
	interval time.Duration
	debounce time.Duration
	maxWait  time.Duration
	retry    time.Duration
	// includeAssets governs whether object bodies are written on EVERY save:
	// periodic, on-request, and the final shutdown save alike. It is
	// !PersistMetadataOnly, so the default persists bodies on every save (matching
	// LocalStack and the "crash-safe" expectation) and --persist-metadata-only is
	// the metadata-only opt-out for cost.
	includeAssets bool

	save      saveFunc
	clock     config.Clock // times the runs of skipped saves
	out       io.Writer
	quiet     bool
	stateFile string

	// dirty is set by markDirty on each mutating request/admin op and cleared
	// atomically at the start of a save, so a mutation landing mid-save
	// re-dirties and is caught by the next tick/cycle.
	dirty atomic.Bool
	// signalCh wakes the on-request loop; buffered(1) with non-blocking sends so
	// markDirty never blocks a request.
	signalCh chan struct{}

	// saveErr holds the error of the last save, nil once a save succeeds.
	// health reads it (owner decision 5).
	saveErr atomic.Pointer[string]
	// skips counts the saves that did not happen because the writers did not
	// come to rest. skippedSince is when the running row of them began, zero
	// when the last save was none, and only the goroutine that saves uses it.
	skips        atomic.Int64
	skippedSince time.Time

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// newFlusher builds a flusher for the given config. All timing knobs get their
// defaults here; tests construct a flusher directly to shrink them.
func newFlusher(
	strategy string, interval time.Duration, includeAssets bool,
	save saveFunc, clock config.Clock, out io.Writer, quiet bool, stateFile string,
) *flusher {
	return &flusher{
		strategy:      strategy,
		interval:      interval,
		debounce:      defaultOnRequestDebounce,
		maxWait:       defaultOnRequestMaxWait,
		retry:         defaultOnRequestRetry,
		includeAssets: includeAssets,
		save:          save,
		clock:         clock,
		out:           out,
		quiet:         quiet,
		stateFile:     stateFile,
		signalCh:      make(chan struct{}, 1),
		stopCh:        make(chan struct{}),
	}
}

// markDirty records that state changed. It is safe to call from any request
// goroutine and never blocks.
func (f *flusher) markDirty() {
	if f == nil {
		return
	}

	f.dirty.Store(true)

	select {
	case f.signalCh <- struct{}{}:
	default:
	}
}

// Start launches the background loop for strategies that save while running.
// on-shutdown and manual have no loop; they act (or don't) only at Stop.
func (f *flusher) Start() {
	if f == nil {
		return
	}

	switch f.strategy {
	case StrategyScheduled:
		f.wg.Add(1)
		go f.scheduledLoop()
	case StrategyOnRequest:
		f.wg.Add(1)
		go f.onRequestLoop()
	}
}

// scheduledLoop saves on each tick when state is dirty. The dirty flag is
// cleared before the save so a concurrent mutation re-dirties for the next tick.
func (f *flusher) scheduledLoop() {
	defer f.wg.Done()

	t := time.NewTicker(f.interval)
	defer t.Stop()

	for {
		select {
		case <-f.stopCh:
			return
		case <-t.C:
			if f.dirty.Swap(false) {
				f.runSave()
			}
		}
	}
}

// onRequestLoop waits for a mutation signal, then coalesces the burst before
// saving. The single-flight save runs inside this goroutine, so a save slower
// than the arrival rate can never overlap itself. State a save left dirty is
// tried again after retry.
func (f *flusher) onRequestLoop() {
	defer f.wg.Done()

	var retry <-chan time.Time

	for {
		select {
		case <-f.stopCh:
			return
		case <-f.signalCh:
			if !f.coalesceAndSave() {
				return
			}
		case <-retry:
			if f.dirty.Swap(false) {
				f.runSave()
			}
		}

		retry = nil
		if f.dirty.Load() {
			retry = time.After(f.retry)
		}
	}
}

// coalesceAndSave, entered after a first mutation signal, waits for the write
// stream to go quiet (debounce) but no longer than maxWait, then performs one
// save. It returns false if Stop was requested mid-coalesce (loop should exit).
func (f *flusher) coalesceAndSave() bool {
	capT := time.NewTimer(f.maxWait)
	defer capT.Stop()

	deb := time.NewTimer(f.debounce)
	defer deb.Stop()

	for {
		select {
		case <-f.stopCh:
			return false
		case <-f.signalCh:
			// More mutations arrived: extend the quiet window, but never past the
			// hard cap.
			if !deb.Stop() {
				select {
				case <-deb.C:
				default:
				}
			}

			deb.Reset(f.debounce)
		case <-deb.C:
			f.dirty.Swap(false)
			f.runSave()

			return true
		case <-capT.C:
			f.dirty.Swap(false)
			f.runSave()

			return true
		}
	}
}

// runSave performs one periodic/on-request save. It honors the same
// includeAssets as the final shutdown save, so object bodies are crash-safe on
// every save by default (and dropped only under --persist-metadata-only). On
// failure it re-marks dirty so the next tick/cycle retries.
func (f *flusher) runSave() {
	if err := f.record(f.save(context.Background(), f.includeAssets)); err != nil {
		f.dirty.Store(true)
	}
}

// record keeps the outcome of a save for health and logs every failure as an
// error naming the state file. A save that was skipped is no failure until
// skips go on for longer than skipAlarm. It returns err.
func (f *flusher) record(err error) error {
	if skipped(err) {
		f.recordSkip(err)

		return err
	}

	f.skippedSince = time.Time{}

	if err == nil {
		f.saveErr.Store(nil)

		return nil
	}

	msg := err.Error()
	f.saveErr.Store(&msg)
	fmt.Fprintf(f.out, "error: save state file %s: %v\n", f.stateFile, err)

	return err
}

func (f *flusher) recordSkip(err error) {
	f.skips.Add(1)

	now := f.clock.Now()
	if f.skippedSince.IsZero() {
		f.skippedSince = now
	}

	// A set saveErr is a failed write or an alarm already given.
	if unsaved := now.Sub(f.skippedSince); unsaved >= f.skipAlarm() && f.saveErr.Load() == nil {
		msg := fmt.Sprintf("not saved for %s: %v", unsaved, err)
		f.saveErr.Store(&msg)
		fmt.Fprintf(f.out, "error: state file %s %s\n", f.stateFile, msg)
	}
}

// skipAlarm is how long saves may be skipped in a row before that is a
// failure.
func (f *flusher) skipAlarm() time.Duration {
	period := f.interval
	if f.strategy == StrategyOnRequest {
		period = f.retry
	}

	return max(skipAlarmPeriods*period, minSkipAlarm)
}

// health returns how many saves were skipped, and ok while state reaches the
// state file. When it does not, the fields name the file and the last error.
func (f *flusher) health() (fields map[string]any, ok bool) {
	if f == nil {
		return nil, true
	}

	fields = map[string]any{healthSkippedSaves: f.skips.Load()}

	msg := f.saveErr.Load()
	if msg == nil {
		return fields, true
	}

	fields[healthStateFile], fields[healthError] = f.stateFile, *msg

	return fields, false
}

// Stop halts the background loop, waits for any in-flight save to finish, then
// performs the single deterministic final save (unless the strategy is manual).
// Because the loop has fully drained before this final save, no earlier save can
// rename over it and regress the on-disk snapshot to an earlier state. While
// writers keep the final save from happening it is tried again until ctx ends.
// A failed final save is returned, so serve exits non-zero.
func (f *flusher) Stop(ctx context.Context) error {
	if f == nil {
		return nil
	}

	close(f.stopCh)
	f.wg.Wait()

	if f.strategy == StrategyManual {
		return nil
	}

	if err := f.record(f.finalSave(ctx)); err != nil {
		return fmt.Errorf("%w: %s: %w", errFinalSave, f.stateFile, err)
	}

	if !f.quiet {
		fmt.Fprintf(f.out, "state saved to %s\n", f.stateFile)
	}

	return nil
}

func (f *flusher) finalSave(ctx context.Context) error {
	for {
		err := f.save(ctx, f.includeAssets)
		if !skipped(err) {
			return err
		}

		select {
		case <-ctx.Done():
			return err
		case <-time.After(finalSaveRetry):
		}
	}
}
