package partition

// Asynchronous, concurrent partition refinement with per-block iteration
// numbers.
//
// Two entry points share one scheduler:
//
//   - RefineFunc/RefineFuncAsync: a boolean predicate compares each element
//     with the block's representative (one class is split off per round).
//   - RefineKey/RefineKeyAsync: a key function computes a signature per
//     element and the block is split into one block per distinct signature
//     (Moore refinement; fewer rounds, hence fewer tasks and re-queues).
//
// Model
//
// Every block B carries an iteration number iter(B). A task for B at level
// k = iter(B) evaluates the split predicate for all elements of B (one
// Moore-style round for this block). Afterwards B is replaced by one or two
// blocks of level k+1. A block that does not split is promoted to k+1, too.
//
// Read rule (snapshot semantics): a task at level k sees exactly the partition
// P_k, i.e., the partition after k rounds. It may only consult blocks with
// iter >= k (P_k is known for them), and for such a block the View resolves
// the block to its ancestor at level k. Every element of the block under
// evaluation is therefore judged against the same partition, even though other
// workers keep refining blocks concurrently. (Reading "something finer" is NOT
// good enough: elements of one block would be judged against different
// partitions and equivalent elements could be separated.) If the View has to
// consult a block with iter < k, the evaluation is flagged stale, its result is
// discarded and the task is parked until some other task made progress.
//
// Progress: a task at the lowest level among all live blocks can never be
// stale, so the system always advances.
//
// Termination: let S be the highest level at which a split happened so far.
// A block that is evaluated cleanly at a level k >= S+1 is parked: it only
// read P_k, and no block at level >= k has split, so P_k is final for it.
// Whenever S rises, all parked blocks are queued again. Refinement is
// finished when the queue is empty, no worker is running, and no task is
// waiting; then every block was evaluated cleanly against the final partition.
//
// Concurrency: a task exclusively owns its block (only the owner changes its
// member list). The structure is published through atomics, so different
// blocks split concurrently without a lock. A single mutex guards only the
// scheduler state (queue, parked, waiting, counters).

import (
	"container/heap"
	"encoding/binary"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

const (
	// finalIter marks blocks that can never split again (singletons).
	finalIter int32 = math.MaxInt32
)

// nextIter is the level of a block with n elements that was produced by a
// round at level k.
func nextIter(k int32, n int) int32 {
	if n <= 1 {
		return finalIter
	}
	return k + 1
}

type pblock struct {
	iter    atomic.Int32 // refinement level this block is valid for
	size    atomic.Int32 // number of elements; readable by any worker
	members []int        // element indices; touched only by the owning task
	// born is the level at which the block came into existence as a block of
	// its own (the root is born at 0, the new block of a split at level k is
	// born at k+1); parent is the block it was split off from. Both are
	// immutable once the block is published.
	born   int32
	parent *pblock
	id     uint64 // unique, immutable; identifies the block in ClassID
}

// ancestor returns the block that contained b's elements in the partition P_k.
func (b *pblock) ancestor(k int32) *pblock {
	for b.born > k {
		b = b.parent
	}
	return b
}

// ParRefinement is a partition that is refined by several workers. Unlike
// Refinement it must not be used by multiple goroutines outside RefineFunc.
type ParRefinement[T comparable] struct {
	items       []T
	index       func(T) int
	hooks       []atomic.Pointer[pblock] // element index -> block, never nil
	staleAborts atomic.Int64
	evals       atomic.Int64
	nextID      atomic.Uint64 // block ids; the root has id 0
}

// NewParRefinement returns the trivial partition (one block) over elems. The
// elements must be pairwise distinct; NewParRefinement panics otherwise.
func NewParRefinement[T comparable](elems []T) *ParRefinement[T] {
	n := len(elems)
	m := make(map[T]int, n)
	p := &ParRefinement[T]{
		items: append([]T(nil), elems...),
		hooks: make([]atomic.Pointer[pblock], n),
	}
	for i, v := range p.items {
		m[v] = i
	}
	if len(m) != n {
		panic("partition: NewParRefinement requires pairwise distinct elements")
	}
	// m is read-only from now on, so index may be called concurrently.
	p.index = func(v T) int {
		if i, ok := m[v]; ok {
			return i
		}
		return -1
	}
	if n == 0 {
		return p
	}
	root := &pblock{members: make([]int, n)}
	for i := range root.members {
		root.members[i] = i
		p.hooks[i].Store(root)
	}
	root.size.Store(int32(n))
	if n > 1 {
		root.iter.Store(0)
	} else {
		root.iter.Store(finalIter)
	}
	return p
}

// Len returns the number of elements.
func (p *ParRefinement[T]) Len() int { return len(p.items) }

// StaleAborts returns how many predicate evaluations were discarded because
// they touched a block that was too old. It is a measure of wasted work.
func (p *ParRefinement[T]) StaleAborts() int64 { return p.staleAborts.Load() }

// Evaluations returns how many block evaluations (tasks) were executed,
// including discarded ones. It measures the scheduling work of a refinement.
func (p *ParRefinement[T]) Evaluations() int64 { return p.evals.Load() }

// ---------------------------------------------------------------------------
// View: what the split predicate sees.
// ---------------------------------------------------------------------------

// View is the partition P_k as seen by the split predicate of a block at level
// k. It only answers about blocks with iter >= k. A View belongs to one task
// and must not be shared between goroutines.
type View[T comparable] struct {
	p     *ParRefinement[T]
	blk   *pblock // the block under evaluation (owned by this task)
	iter  int32
	stale bool
}

// Iter returns the level of the block currently being refined.
func (v *View[T]) Iter() int { return int(v.iter) }

// Rep returns a representative of the block under evaluation. It is stable for
// the whole task and across retries after a stale abort. A typical predicate
// compares an element with Rep(): the block then splits into "behaves like
// the representative" and "behaves differently".
func (v *View[T]) Rep() T { return v.p.items[v.blk.members[0]] }

// usable reports whether P_k is known for b. Otherwise the view turns stale.
func (v *View[T]) usable(b *pblock) bool {
	if b.iter.Load() < v.iter { // too old: b has not completed round k-1 yet
		v.stale = true
		return false
	}
	return true
}

// Equivalent reports whether x and y are in the same block of the partition
// P_k (k = Iter()). If it has to look at a block that has not reached level k
// yet, it returns false and marks the task stale: the result is then discarded
// and the task is retried later. Untracked elements are never equivalent to
// anything.
func (v *View[T]) Equivalent(x, y T) bool {
	if v.stale {
		return false
	}
	ix, iy := v.p.index(x), v.p.index(y)
	if ix < 0 || iy < 0 {
		return false
	}
	if ix == iy {
		return true
	}
	return v.same(ix, iy, v.p.hooks[ix].Load(), v.p.hooks[iy].Load())
}

// same decides Equivalent for the blocks bx and by that were loaded from
// hooks[ix] and hooks[iy] (possibly a while ago: the goroutine may have been
// descheduled between the two loads).
//
// A block pointer is never assigned to an element again once the element has
// moved on, so "both hooks still hold the loaded blocks" at the re-check means
// they held during the whole interval. Together with the level checks that
// precede the re-check this gives a consistent snapshot, in which both blocks
// have completed round k-1. Without the re-check even a "same block" answer
// can be wrong: x may have been split off bx before y was loaded, and y later
// was found in bx again.
func (v *View[T]) same(ix, iy int, bx, by *pblock) bool {
	if !v.usable(bx) || !v.usable(by) {
		return false
	}
	if v.p.hooks[ix].Load() != bx || v.p.hooks[iy].Load() != by {
		v.stale = true // torn snapshot: retry the task later
		return false
	}
	return bx == by || bx.ancestor(v.iter) == by.ancestor(v.iter)
}

// ClassID identifies a block of the partition P_k. Two elements have the same
// ClassID in a view iff they are equivalent in P_k.
type ClassID uint64

// Class returns the class of x in the partition P_k (k = Iter()). If x is
// untracked it returns false. If the class is not known yet (x's block has not
// reached level k) it returns false and marks the task stale.
func (v *View[T]) Class(x T) (ClassID, bool) {
	if v.stale {
		return 0, false
	}
	i := v.p.index(x)
	if i < 0 {
		return 0, false
	}
	return v.classOf(i, v.p.hooks[i].Load())
}

// classOf is Class for the block b that was loaded from hooks[i]. The re-check
// is needed even for a single element: if x left b at a level below k since b
// was loaded, b.ancestor(k) is not x's class in P_k.
func (v *View[T]) classOf(i int, b *pblock) (ClassID, bool) {
	if !v.usable(b) {
		return 0, false
	}
	if v.p.hooks[i].Load() != b {
		v.stale = true
		return 0, false
	}
	return ClassID(b.ancestor(v.iter).id), true
}

// Key is a comparable signature built from integers, for use as the key type
// of RefineKey.
type Key string

// MakeKey builds a Key from parts, e.g., the acceptance flag and the classes of
// the successors of a state.
func MakeKey(parts ...uint64) Key {
	buf := make([]byte, 0, 8*len(parts))
	for _, x := range parts {
		buf = binary.LittleEndian.AppendUint64(buf, x)
	}
	return Key(buf)
}

// ---------------------------------------------------------------------------
// Task queues.
// ---------------------------------------------------------------------------

// Task is a queued unit of work: refine one block at the level it had when it
// was queued. Custom TaskQueue implementations may use Level for ordering.
type Task struct {
	level int32
	blk   *pblock
}

// Level returns the refinement level at which the task evaluates its block.
func (t Task) Level() int { return int(t.level) }

// TaskQueue orders runnable tasks. It is only accessed while the scheduler
// holds its mutex, so implementations need not be thread-safe. The order is a
// performance knob (it influences the number of stale aborts), not a
// correctness issue. A queue must not be reused across RefineFunc calls while
// it is non-empty.
type TaskQueue interface {
	Push(Task)
	Pop() (Task, bool) // false if the queue is empty
	Len() int
}

type fifoQueue struct {
	buf  []Task
	head int
}

// NewFIFOQueue returns a first-in-first-out queue.
func NewFIFOQueue() TaskQueue { return &fifoQueue{} }

func (q *fifoQueue) Len() int { return len(q.buf) - q.head }

func (q *fifoQueue) Push(t Task) { q.buf = append(q.buf, t) }

func (q *fifoQueue) Pop() (Task, bool) {
	if q.Len() == 0 {
		return Task{}, false
	}
	t := q.buf[q.head]
	q.buf[q.head] = Task{} // release the block reference
	q.head++
	// Compact once the consumed prefix dominates, so memory does not leak.
	if q.head > 64 && q.head*2 >= len(q.buf) {
		n := copy(q.buf, q.buf[q.head:])
		clear(q.buf[n:])
		q.buf, q.head = q.buf[:n], 0
	}
	return t, true
}

type heapItem struct {
	Task
	seq uint64 // insertion order: ties are broken FIFO for stability
}

type taskHeap []heapItem

func (h taskHeap) Len() int { return len(h) }
func (h taskHeap) Less(i, j int) bool {
	if h[i].level != h[j].level {
		return h[i].level < h[j].level
	}
	return h[i].seq < h[j].seq
}
func (h taskHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *taskHeap) Push(x any)   { *h = append(*h, x.(heapItem)) }
func (h *taskHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	old[n-1] = heapItem{}
	*h = old[:n-1]
	return x
}

type heapQueue struct {
	h   taskHeap
	seq uint64
}

// NewHeapQueue returns a priority queue that pops the task with the lowest
// level first (FIFO among equal levels). Lagging blocks run first, which
// minimizes stale aborts.
func NewHeapQueue() TaskQueue { return &heapQueue{} }

func (q *heapQueue) Len() int { return len(q.h) }

func (q *heapQueue) Push(t Task) {
	q.seq++
	heap.Push(&q.h, heapItem{Task: t, seq: q.seq})
}

func (q *heapQueue) Pop() (Task, bool) {
	if len(q.h) == 0 {
		return Task{}, false
	}
	return heap.Pop(&q.h).(heapItem).Task, true
}

// ---------------------------------------------------------------------------
// Scheduler.
// ---------------------------------------------------------------------------

// RefineFuncAsync is the parallel counterpart of RefineFunc. It refines the
// trivial partition over elems and then calls head for the first element of
// each block and tail(first, other) for the remaining elements.
//
// split(v, x) reports whether x is separated from the block's representative
// (v.Rep()). It must be a deterministic function of x and of the answers
// obtained through v, and may be called again for the same element after a
// stale abort. If split returns true for every element of a block, the block
// is not split (in contrast to the sequential RefineFunc, which would not
// terminate). workers <= 0 means GOMAXPROCS; q == nil means a heap queue.
func RefineFuncAsync[T comparable](head func(T), tail func(T, T), elems []T,
	split func(*View[T], T) bool, workers int, q TaskQueue) {
	if len(elems) == 0 {
		return
	}
	p := NewParRefinement(elems)
	p.RefineFunc(split, workers, q)
	p.Apply(head, tail)
}

// RefineKeyAsync refines the trivial partition over elems by signatures and
// then calls head and tail as RefineFuncAsync does. In every round, a block is
// split into one block per distinct value of key(v, x). key must be a
// deterministic function of x and of the answers obtained through v (e.g.,
// v.Class), and may be called again for the same element after a stale abort.
// Elements with different keys are separated for good, so key must only
// distinguish elements that really differ. workers <= 0 means GOMAXPROCS;
// q == nil means a heap queue.
func RefineKeyAsync[T, K comparable](head func(T), tail func(T, T), elems []T,
	key func(*View[T], T) K, workers int, q TaskQueue) {
	if len(elems) == 0 {
		return
	}
	p := NewParRefinement(elems)
	RefineKey(p, key, workers, q)
	p.Apply(head, tail)
}

// RefineFunc refines the partition until it is stable, i.e., until every
// block has been evaluated without a split against the final partition. See
// RefineFuncAsync for the requirements on split.
func (p *ParRefinement[T]) RefineFunc(split func(*View[T], T) bool, workers int, q TaskQueue) {
	p.run(func(v *View[T], b *pblock) [][]int {
		var moved, kept []int
		for _, i := range b.members {
			if split(v, p.items[i]) {
				moved = append(moved, i)
			} else {
				kept = append(kept, i)
			}
			if v.stale {
				return nil
			}
		}
		if len(moved) == 0 || len(kept) == 0 {
			return nil
		}
		return [][]int{kept, moved}
	}, workers, q)
}

// RefineKey refines p until it is stable, splitting blocks by signature. See
// RefineKeyAsync for the requirements on key. (It is a function rather than a
// method because methods cannot have type parameters.)
func RefineKey[T, K comparable](p *ParRefinement[T], key func(*View[T], T) K, workers int, q TaskQueue) {
	p.run(func(v *View[T], b *pblock) [][]int {
		groupOf := make(map[K]int)
		var groups [][]int
		for _, i := range b.members {
			k := key(v, p.items[i])
			if v.stale {
				return nil
			}
			g, ok := groupOf[k]
			if !ok {
				g = len(groups)
				groupOf[k] = g
				groups = append(groups, nil)
			}
			groups[g] = append(groups[g], i)
		}
		// groups[0] is the group of the block's first member (the
		// representative); it keeps the identity of the block.
		if len(groups) < 2 {
			return nil
		}
		return groups
	}, workers, q)
}

// run is the scheduler shared by RefineFunc and RefineKey. eval evaluates all
// members of b against the partition seen through v. It returns the groups
// into which b splits (groups[0] stays in b), or nil if b does not split. If
// v.stale becomes true, eval must return at once; its result is discarded.
func (p *ParRefinement[T]) run(eval func(v *View[T], b *pblock) [][]int, workers int, q TaskQueue) {
	if len(p.items) == 0 {
		return
	}
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if q == nil {
		q = NewHeapQueue()
	}

	var (
		mu       sync.Mutex // guards the scheduler state below, including q
		cond     = sync.NewCond(&mu)
		waiting  []*pblock // tasks that hit a stale block
		parked   []*pblock // blocks found stable at level >= maxSplit+1
		running  int
		maxSplit int32 = -1 // highest level at which some block was split
		finished bool
	)

	// push queues b at its current level. The caller holds mu and b has no
	// owner, so b.iter cannot change while it is queued.
	push := func(b *pblock) { q.Push(Task{level: b.iter.Load(), blk: b}) }
	pushAll := func(bs []*pblock) {
		for _, b := range bs {
			push(b)
		}
	}

	if root := p.hooks[0].Load(); root.size.Load() > 1 {
		push(root)
	}

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for {
				// 1. Get a task, or detect global termination.
				mu.Lock()
				for q.Len() == 0 && !finished {
					if running == 0 {
						if len(waiting) > 0 {
							// Nothing runs: the lowest waiting task cannot be
							// stale any more, so retry all of them.
							pushAll(waiting)
							waiting = nil
							break
						}
						finished = true
						cond.Broadcast()
						break
					}
					cond.Wait()
				}
				if finished {
					mu.Unlock()
					return
				}
				t, _ := q.Pop()
				b := t.blk
				running++
				mu.Unlock()

				// 2. Evaluate without holding any lock. b is exclusively ours;
				// other blocks are only read via atomics.
				p.evals.Add(1)
				k := t.level
				v := &View[T]{p: p, blk: b, iter: k}
				groups := eval(v, b)

				// 3. Publish the structural result (lock-free: b is ours).
				var created []*pblock
				if v.stale {
					p.staleAborts.Add(1)
				} else if len(groups) > 1 {
					created = p.splitBlockN(b, k, groups)
				} else {
					// Unchanged: b is its own block in P_{k+1}.
					b.iter.Store(nextIter(k, len(b.members)))
				}

				// 4. Update the scheduler state.
				mu.Lock()
				running--
				switch {
				case v.stale:
					waiting = append(waiting, b)
				case created != nil:
					if k > maxSplit {
						maxSplit = k
						pushAll(parked) // their evidence is outdated
						parked = nil
					}
					if b.size.Load() > 1 {
						push(b)
					}
					for _, nb := range created {
						if nb.size.Load() > 1 {
							push(nb)
						}
					}
				case k >= maxSplit+1:
					parked = append(parked, b) // stable w.r.t. current partition
				default:
					push(b) // not yet at level maxSplit+1
				}
				if !v.stale { // some block advanced: stale tasks may run now
					pushAll(waiting)
					waiting = nil
				}
				cond.Broadcast()
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
}

// splitBlockN splits b at level k into the given groups: groups[0] stays in b,
// every other group becomes a new block (born at k+1, child of b), which is
// returned. Each new block is fully initialized before its hooks are
// published, and b's final level is stored last: until then b still has level
// k, so a reader that needs P_{k+1} treats b as too old and never uses a
// half-finished split.
func (p *ParRefinement[T]) splitBlockN(b *pblock, k int32, groups [][]int) []*pblock {
	created := make([]*pblock, 0, len(groups)-1)
	for _, g := range groups[1:] {
		nb := &pblock{members: g, born: k + 1, parent: b, id: p.nextID.Add(1)}
		nb.size.Store(int32(len(g)))
		nb.iter.Store(nextIter(k, len(g)))
		for _, i := range g {
			p.hooks[i].Store(nb)
		}
		created = append(created, nb)
	}
	b.members = groups[0]
	b.size.Store(int32(len(groups[0])))
	b.iter.Store(nextIter(k, len(groups[0])))
	return created
}

// splitBlock is the two-way special case of splitBlockN.
func (p *ParRefinement[T]) splitBlock(b *pblock, k int32, moved, kept []int) *pblock {
	return p.splitBlockN(b, k, [][]int{kept, moved})[0]
}

// ---------------------------------------------------------------------------
// Queries on a finished partition (not safe during RefineFunc).
// ---------------------------------------------------------------------------

// Apply mirrors Refinement.Apply: head for the first element of each block,
// tail(first, other) for the remaining elements.
func (p *ParRefinement[T]) Apply(head func(T), tail func(T, T)) {
	first := make(map[*pblock]T, len(p.items))
	for i, x := range p.items {
		b := p.hooks[i].Load()
		if f, ok := first[b]; !ok {
			first[b] = x
			if head != nil {
				head(x)
			}
		} else if tail != nil {
			tail(f, x)
		}
	}
}

// Equivalent reports whether x and y are in the same block.
func (p *ParRefinement[T]) Equivalent(x, y T) bool {
	ix, iy := p.index(x), p.index(y)
	if ix < 0 || iy < 0 {
		return false
	}
	return p.hooks[ix].Load() == p.hooks[iy].Load()
}

// Count returns the number of blocks.
func (p *ParRefinement[T]) Count() int {
	c := 0
	p.Apply(func(T) { c++ }, nil)
	return c
}

// Blocks returns the blocks as slices of elements (in order of first
// appearance of their elements in the input).
func (p *ParRefinement[T]) Blocks() [][]T {
	idx := make(map[*pblock]int)
	var out [][]T
	for i, x := range p.items {
		b := p.hooks[i].Load()
		j, ok := idx[b]
		if !ok {
			j = len(out)
			idx[b] = j
			out = append(out, nil)
		}
		out[j] = append(out[j], x)
	}
	return out
}
