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
    "encoding/binary"
    "math"
    "runtime"
    "sync"
    "sync/atomic"

    "github.com/flxch/container/queue"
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
// elements must be pairwise distinct; NewParRefinement panics otherwise. If the
// elements are the integers 0, ..., n-1, NewParRefinementInt is cheaper.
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
    p.initRoot()
    return p
}

// NewParRefinementInt returns the trivial partition (one block) over the
// integers 0, ..., n-1. It is the fast path for this common case: the element
// is its own index, so there is no map from elements to indices (saving its
// construction time and memory, and a hash lookup for every View.Equivalent,
// View.Class and Equivalent call), and there is no check for duplicates.
// Integers outside 0, ..., n-1 are untracked. It panics if n < 0.
func NewParRefinementInt(n int) *ParRefinement[int] {
    if n < 0 {
        panic("partition: NewParRefinementInt requires n >= 0")
    }
    p := &ParRefinement[int]{
        items: make([]int, n),
        hooks: make([]atomic.Pointer[pblock], n),
    }
    for i := range p.items {
        p.items[i] = i
    }
    p.index = func(v int) int {
        if uint(v) < uint(n) { // one comparison covers v < 0 and v >= n
            return v
        }
        return -1
    }
    p.initRoot()
    return p
}

// initRoot creates the single block that contains all elements.
func (p *ParRefinement[T]) initRoot() {
    n := len(p.items)
    if n == 0 {
        return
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
// and must not be shared between goroutines. It is reused for the next task of
// the worker, so the split or key function must not retain it after it returns.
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
//
// TaskQueue is an instantiation of the generic queue.Queue, so the FIFO and
// heap implementations of package queue (and any other queue.Queue[Task]) can
// be used.
type TaskQueue = queue.Queue[Task]

// NewFIFOQueue returns a first-in-first-out queue.
func NewFIFOQueue() TaskQueue { return queue.NewFIFO[Task]() }

// NewHeapQueue returns a priority queue that pops the task with the lowest
// level first (FIFO among equal levels). Lagging blocks run first, which
// minimizes stale aborts.
func NewHeapQueue() TaskQueue {
    return queue.NewHeap(func(a, b Task) bool { return a.level < b.level })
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
    p.RefineKey(key, workers, q)
    p.Apply(head, tail)
}

// RefineFuncAsyncInt is RefineFuncAsync for the elements 0, ..., n-1. It avoids
// the slice of elements (which the caller would have to allocate and the
// library to copy) and the map from elements to indices. n == 0 does nothing;
// it panics if n < 0.
func RefineFuncAsyncInt(head func(int), tail func(int, int), n int,
    split func(*View[int], int) bool, workers int, q TaskQueue) {
    if n == 0 {
        return
    }
    p := NewParRefinementInt(n)
    p.RefineFunc(split, workers, q)
    p.Apply(head, tail)
}

// RefineKeyAsyncInt is RefineKeyAsync for the elements 0, ..., n-1. See
// RefineFuncAsyncInt for the differences to the general version.
func RefineKeyAsyncInt[K comparable](head func(int), tail func(int, int), n int,
    key func(*View[int], int) K, workers int, q TaskQueue) {
    if n == 0 {
        return
    }
    p := NewParRefinementInt(n)
    p.RefineKey(key, workers, q)
    p.Apply(head, tail)
}

// RefineFunc refines the partition until it is stable, i.e., until every
// block has been evaluated without a split against the final partition. See
// RefineFuncAsync for the requirements on split.
func (p *ParRefinement[T]) RefineFunc(split func(*View[T], T) bool, workers int, q TaskQueue) {
    p.run(func(v *View[T], b *pblock, gid []int32) int {
        moved := 0
        for j, i := range b.members {
            if split(v, p.items[i]) {
                gid[j] = 1
                moved++
            } else {
                gid[j] = 0
            }
            if v.stale {
                return 0
            }
        }
        if moved == 0 || moved == len(b.members) {
            return 1 // no split
        }
        return 2 // group 0: kept, group 1: moved
    }, workers, q)
}

// RefineKey refines p until it is stable, splitting blocks by signature. See
// RefineKeyAsync for the requirements on key. The key type K is inferred from
// key. (A method with its own type parameter requires Go 1.27.)
func (p *ParRefinement[T]) RefineKey[K comparable](key func(*View[T], T) K, workers int, q TaskQueue) {
    // The maps that group the members of a block by key are reused between
    // tasks (and between workers) through a pool.
    mapPool := sync.Pool{New: func() any { return make(map[K]int) }}
    p.run(func(v *View[T], b *pblock, gid []int32) int {
        groupOf := mapPool.Get().(map[K]int)
        ng := 0
        for j, i := range b.members {
            k := key(v, p.items[i])
            if v.stale {
                ng = 0
                break
            }
            g, ok := groupOf[k]
            if !ok {
                g = len(groupOf)
                groupOf[k] = g
            }
            gid[j] = int32(g)
        }
        if !v.stale {
            ng = len(groupOf)
        }
        if len(groupOf) <= maxPooledMap { // do not keep huge maps alive in the pool
            clear(groupOf)
            mapPool.Put(groupOf)
        }
        // Group 0 is the group of the block's first member (the
        // representative); it keeps the identity of the block.
        if ng < 2 && ng != 0 {
            return 1 // no split
        }
        return ng
    }, workers, q)
}

// run is the scheduler shared by RefineFunc and RefineKey. eval evaluates all
// members of b against the partition seen through v: it writes the group of
// the j-th member of b into gid[j] (groups are numbered from 0 without gaps)
// and returns the number of groups; 1 means "b does not split". If v.stale
// becomes true, eval must return 0 at once; its result is discarded.
//
// Every worker owns a scratch (taken from a pool) for the buffers that a task
// needs temporarily, and one View that is reused for all its tasks.
func (p *ParRefinement[T]) run(eval func(v *View[T], b *pblock, gid []int32) int, workers int, q TaskQueue) {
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
            sc := getScratch()
            defer putScratch(sc)
            v := &View[T]{p: p} // reused for all tasks of this worker
            for {
                // 1. Get a task, or detect global termination.
                mu.Lock()
                for q.Len() == 0 && !finished {
                    if running == 0 {
                        if len(waiting) > 0 {
                            // Nothing runs: the lowest waiting task cannot be
                            // stale any more, so retry all of them.
                            pushAll(waiting)
                            waiting = waiting[:0] // keep the backing array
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
                v.blk, v.iter, v.stale = b, k, false
                gid := sc.gidFor(len(b.members))
                ngroups := eval(v, b, gid)

                // 3. Publish the structural result (lock-free: b is ours).
                var created []*pblock
                if v.stale {
                    p.staleAborts.Add(1)
                } else if ngroups > 1 {
                    groups := sc.partition(b.members, gid, ngroups)
                    created = p.splitBlockN(b, k, groups, sc)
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
                        pushAll(parked)     // their evidence is outdated
                        parked = parked[:0] // keep the backing array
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
                    waiting = waiting[:0] // keep the backing array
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
// returned (in sc's buffer: valid until the next call with sc). Each new block
// is fully initialized before its hooks are published, and b's final level is
// stored last: until then b still has level k, so a reader that needs P_{k+1}
// treats b as too old and never uses a half-finished split.
//
// Blocks are never recycled: an old block stays reachable through the parent
// pointers of its descendants (View answers about P_k walk them), and reusing
// a block pointer would defeat the re-check of the hooks (ABA). Their
// allocation is amortized with slabs instead.
func (p *ParRefinement[T]) splitBlockN(b *pblock, k int32, groups [][]int, sc *scratch) []*pblock {
    created := sc.created[:0]
    for _, g := range groups[1:] {
        nb := sc.newBlock()
        nb.members = g
        nb.born = k + 1
        nb.parent = b
        nb.id = p.nextID.Add(1)
        nb.size.Store(int32(len(g)))
        nb.iter.Store(nextIter(k, len(g)))
        for _, i := range g {
            p.hooks[i].Store(nb)
        }
        created = append(created, nb)
    }
    sc.created = created
    b.members = groups[0]
    b.size.Store(int32(len(groups[0])))
    b.iter.Store(nextIter(k, len(groups[0])))
    return created
}

// splitBlock is the two-way special case of splitBlockN (used by tests).
func (p *ParRefinement[T]) splitBlock(b *pblock, k int32, moved, kept []int) *pblock {
    return p.splitBlockN(b, k, [][]int{kept, moved}, new(scratch))[0]
}

// ---------------------------------------------------------------------------
// Scratch space of a worker.
// ---------------------------------------------------------------------------

const (
    slabSize     = 64      // blocks allocated at once
    maxPooledMap = 1 << 12 // larger group maps are not kept in the pool
    maxKeepInts  = 1 << 20 // larger scratch buffers are not kept in the pool
)

// scratch holds the buffers that a worker needs for one task at a time. It is
// not specific to an element type, so scratch values are pooled across
// refinements.
type scratch struct {
    gid     []int32   // group of each member of the block under evaluation
    counts  []int     // per group: size, then write cursor
    buf     []int     // reordering buffer
    groups  [][]int   // the groups of a split: sub-slices of the block's members
    created []*pblock // the new blocks of a split
    slab    []pblock  // blocks that are not handed out yet
}

var scratchPool = sync.Pool{New: func() any { return new(scratch) }}

func getScratch() *scratch { return scratchPool.Get().(*scratch) }

// putScratch gives sc back to the pool. It first drops everything that would
// keep a finished partition alive (blocks, member arrays) and does not keep
// buffers that are large.
func putScratch(sc *scratch) {
    sc.slab = nil // the rest of the slab belongs to the finished partition
    clear(sc.created[:cap(sc.created)])
    clear(sc.groups[:cap(sc.groups)])
    if cap(sc.buf) > maxKeepInts || cap(sc.gid) > maxKeepInts {
        return
    }
    scratchPool.Put(sc)
}

// gidFor returns a slice of m group ids.
func (sc *scratch) gidFor(m int) []int32 {
    if cap(sc.gid) < m {
        sc.gid = make([]int32, m)
    }
    return sc.gid[:m]
}

// newBlock returns a zero block from the worker's slab.
func (sc *scratch) newBlock() *pblock {
    if len(sc.slab) == 0 {
        sc.slab = make([]pblock, slabSize)
    }
    b := &sc.slab[0]
    sc.slab = sc.slab[1:]
    return b
}

// partition reorders members in place so that the members of group 0 come
// first, then those of group 1, and so on (stable: the order inside a group is
// kept), and returns the groups as sub-slices of members. gid[j] is the group
// of members[j]; there are ng groups. No slice is allocated per group: all
// groups share the backing array of members, and their capacity is limited so
// that no append can reach into a neighbor.
func (sc *scratch) partition(members []int, gid []int32, ng int) [][]int {
    if cap(sc.counts) < 2*ng {
        sc.counts = make([]int, 2*ng)
    }
    sizes, pos := sc.counts[:ng], sc.counts[ng:2*ng]
    clear(sizes)
    for _, g := range gid {
        sizes[g]++
    }
    off := 0
    for g, n := range sizes {
        pos[g] = off
        off += n
    }
    if cap(sc.buf) < len(members) {
        sc.buf = make([]int, len(members))
    }
    buf := sc.buf[:len(members)]
    for j, m := range members {
        g := gid[j]
        buf[pos[g]] = m
        pos[g]++
    }
    copy(members, buf)

    groups := sc.groups[:0]
    off = 0
    for _, n := range sizes {
        groups = append(groups, members[off:off+n:off+n])
        off += n
    }
    sc.groups = groups
    return groups
}

// ---------------------------------------------------------------------------
// Queries on a finished partition (not safe during RefineFunc).
// ---------------------------------------------------------------------------

// blockIDs returns an upper bound for the ids of all blocks. Block ids are
// dense (0, 1, 2, ...), so per-block data of a finished partition can be kept
// in a slice indexed by id instead of a map keyed by pointer.
func (p *ParRefinement[T]) blockIDs() int { return int(p.nextID.Load()) + 1 }

// Apply mirrors Refinement.Apply: head for the first element of each block,
// tail(first, other) for the remaining elements. It only reads the partition,
// so it may be called concurrently with other queries.
func (p *ParRefinement[T]) Apply(head func(T), tail func(T, T)) {
    first := make([]int, p.blockIDs()) // block id -> index of its first element
    for i := range first {
        first[i] = -1
    }
    for i, x := range p.items {
        b := p.hooks[i].Load()
        if f := first[b.id]; f < 0 {
            first[b.id] = i
            if head != nil {
                head(x)
            }
        } else if tail != nil {
            tail(p.items[f], x)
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
    seen := make([]bool, p.blockIDs())
    c := 0
    for i := range p.items {
        if id := p.hooks[i].Load().id; !seen[id] {
            seen[id] = true
            c++
        }
    }
    return c
}

// Blocks returns the blocks as slices of elements (in order of first
// appearance of their elements in the input).
func (p *ParRefinement[T]) Blocks() [][]T {
    idx := make([]int, p.blockIDs()) // block id -> position in out
    for i := range idx {
        idx[i] = -1
    }
    var out [][]T
    for i, x := range p.items {
        b := p.hooks[i].Load()
        j := idx[b.id]
        if j < 0 {
            j = len(out)
            idx[b.id] = j
            out = append(out, make([]T, 0, b.size.Load()))
        }
        out[j] = append(out[j], x)
    }
    return out
}
