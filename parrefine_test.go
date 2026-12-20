package partition_test

import (
    "math/rand"
    "reflect"
    "sort"
    "sync"
    "sync/atomic"
    "testing"

    "github.com/flxch/partition"
    "github.com/flxch/container/queue"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// randomQueue pops in random order. Any order must give the same partition.
type randomQueue struct {
    rng *rand.Rand
    buf []partition.Task
}

func newRandomQueue(seed int64) partition.TaskQueue {
    return &randomQueue{rng: rand.New(rand.NewSource(seed))}
}
func (q *randomQueue) Len() int              { return len(q.buf) }
func (q *randomQueue) Push(t partition.Task) { q.buf = append(q.buf, t) }
func (q *randomQueue) Pop() (partition.Task, bool) {
    if len(q.buf) == 0 {
        return partition.Task{}, false
    }
    i := q.rng.Intn(len(q.buf))
    t := q.buf[i]
    q.buf[i] = q.buf[len(q.buf)-1]
    q.buf = q.buf[:len(q.buf)-1]
    return t, true
}

type queueFactory struct {
    name string
    new  func(seed int64) partition.TaskQueue
}

var queues = []queueFactory{
    {"fifo", func(int64) partition.TaskQueue { return partition.NewFIFOQueue() }},
    {"heap", func(int64) partition.TaskQueue { return partition.NewHeapQueue() }},
    {"random", newRandomQueue},
    {"nil(default)", func(int64) partition.TaskQueue { return nil }},
}

// normalize maps every int element 0..n-1 to the minimum element of its block,
// which makes partitions comparable independently of block identity/order.
func normalize(n int, blocks [][]int) []int {
    rep := make([]int, n)
    for _, b := range blocks {
        m := b[0]
        for _, x := range b {
            if x < m {
                m = x
            }
        }
        for _, x := range b {
            rep[x] = m
        }
    }
    return rep
}

func collectBlocks(apply func(head func(int), tail func(int, int))) [][]int {
    idx := map[int]int{}
    var blocks [][]int
    apply(func(h int) {
        idx[h] = len(blocks)
        blocks = append(blocks, []int{h})
    }, func(h, x int) {
        blocks[idx[h]] = append(blocks[idx[h]], x)
    })
    return blocks
}

func ints(n int) []int {
    s := make([]int, n)
    for i := range s {
        s[i] = i
    }
    return s
}

// dfa is a complete deterministic automaton on states 0..n-1.
type dfa struct {
    delta [][]int
    acc   []bool
}

func randomDFA(rng *rand.Rand, n, k int, pAcc float64) dfa {
    d := dfa{delta: make([][]int, n), acc: make([]bool, n)}
    for s := 0; s < n; s++ {
        d.acc[s] = rng.Float64() < pAcc
        d.delta[s] = make([]int, k)
        for a := range d.delta[s] {
            d.delta[s][a] = rng.Intn(n)
        }
    }
    return d
}

// mooreReference is a plain sequential Moore refinement (reference result).
func (d dfa) mooreReference() []int {
    n := len(d.acc)
    class := make([]int, n)
    for s := range class {
        if d.acc[s] {
            class[s] = 1
        }
    }
    count := -1
    for {
        ids := map[string]int{}
        next := make([]int, n)
        for s := 0; s < n; s++ {
            sig := []int{class[s]}
            for _, t := range d.delta[s] {
                sig = append(sig, class[t])
            }
            key := string(intsToBytes(sig))
            id, ok := ids[key]
            if !ok {
                id = len(ids)
                ids[key] = id
            }
            next[s] = id
        }
        class = next
        if len(ids) == count {
            break
        }
        count = len(ids)
    }
    // normalize to the minimum element per class
    min := map[int]int{}
    rep := make([]int, n)
    for s := 0; s < n; s++ {
        if _, ok := min[class[s]]; !ok {
            min[class[s]] = s
        }
        rep[s] = min[class[s]]
    }
    return rep
}

func intsToBytes(a []int) []byte {
    b := make([]byte, 0, 4*len(a))
    for _, x := range a {
        b = append(b, byte(x), byte(x>>8), byte(x>>16), byte(x>>24))
    }
    return b
}

// splitFor is the split predicate for DFA minimization (representative
// variant). The view enforces the level rule, so the predicate stays naive.
func (d dfa) splitFor() func(*partition.View[int], int) bool {
    return func(v *partition.View[int], s int) bool {
        r := v.Rep()
        if d.acc[s] != d.acc[r] {
            return true
        }
        for a := range d.delta[s] {
            if !v.Equivalent(d.delta[s][a], d.delta[r][a]) {
                return true
            }
        }
        return false
    }
}

// keyFor is the signature (Moore) variant of splitFor: the signature of a
// state is its acceptance flag plus the P_k classes of its successors.
func (d dfa) keyFor() func(*partition.View[int], int) partition.Key {
    return func(v *partition.View[int], s int) partition.Key {
        parts := make([]uint64, 0, 1+len(d.delta[s]))
        if d.acc[s] {
            parts = append(parts, 1)
        } else {
            parts = append(parts, 0)
        }
        for _, succ := range d.delta[s] {
            c, ok := v.Class(succ)
            if !ok {
                return "" // stale: the task is retried, this result is dropped
            }
            parts = append(parts, uint64(c))
        }
        return partition.MakeKey(parts...)
    }
}

// ---------------------------------------------------------------------------
// Basic behaviour
// ---------------------------------------------------------------------------

func TestEmptyInput(t *testing.T) {
    called := false
    partition.RefineFuncAsync(func(int) { called = true }, func(int, int) { called = true },
        nil, func(*partition.View[int], int) bool { return true }, 4, nil)
    if called {
        t.Fatal("head/tail must not be called for empty input")
    }
    p := partition.NewParRefinement[int](nil)
    p.RefineFunc(func(*partition.View[int], int) bool { return true }, 2, nil)
    if p.Len() != 0 || p.Count() != 0 {
        t.Fatalf("empty partition: Len=%d Count=%d", p.Len(), p.Count())
    }
}

func TestSingleElement(t *testing.T) {
    var heads []int
    partition.RefineFuncAsync(func(x int) { heads = append(heads, x) }, nil, []int{42},
        func(*partition.View[int], int) bool { t.Fatal("predicate must not run for a singleton"); return false }, 2, nil)
    if !reflect.DeepEqual(heads, []int{42}) {
        t.Fatalf("got %v", heads)
    }
}

func TestDuplicateElementsPanic(t *testing.T) {
    defer func() {
        if recover() == nil {
            t.Fatal("expected panic for duplicate elements")
        }
    }()
    partition.NewParRefinement([]int{1, 2, 2})
}

func TestNoSplit(t *testing.T) {
    for _, qf := range queues {
        t.Run(qf.name, func(t *testing.T) {
            p := partition.NewParRefinement(ints(50))
            p.RefineFunc(func(*partition.View[int], int) bool { return false }, 4, qf.new(1))
            if p.Count() != 1 {
                t.Fatalf("want 1 block, got %d", p.Count())
            }
        })
    }
}

func TestAlwaysTrueDoesNotSplit(t *testing.T) {
    // Documented semantics: "true for every element" is no split.
    p := partition.NewParRefinement(ints(20))
    p.RefineFunc(func(*partition.View[int], int) bool { return true }, 4, nil)
    if p.Count() != 1 {
        t.Fatalf("want 1 block, got %d", p.Count())
    }
}

func TestSplitByResidue(t *testing.T) {
    // The predicate depends only on the element: classes are residues mod 5.
    for _, qf := range queues {
        for _, workers := range []int{1, 3, 8} {
            t.Run(qf.name, func(t *testing.T) {
                p := partition.NewParRefinement(ints(200))
                p.RefineFunc(func(v *partition.View[int], x int) bool { return x%5 != v.Rep()%5 }, workers, qf.new(7))
                if p.Count() != 5 {
                    t.Fatalf("want 5 blocks, got %d", p.Count())
                }
                for x := 0; x < 200; x++ {
                    for y := 0; y < 200; y += 17 {
                        if p.Equivalent(x, y) != (x%5 == y%5) {
                            t.Fatalf("Equivalent(%d,%d) wrong", x, y)
                        }
                    }
                }
            })
        }
    }
}

func TestEquivalentUntracked(t *testing.T) {
    p := partition.NewParRefinement(ints(5))
    if p.Equivalent(0, 99) || p.Equivalent(98, 99) {
        t.Fatal("untracked elements are never equivalent")
    }
}

func TestApplyHeadTail(t *testing.T) {
    p := partition.NewParRefinement(ints(30))
    p.RefineFunc(func(v *partition.View[int], x int) bool { return x%3 != v.Rep()%3 }, 2, nil)

    heads := map[int]bool{}
    seen := 0
    p.Apply(func(h int) { heads[h] = true; seen++ }, func(h, x int) {
        if !heads[h] {
            t.Fatalf("tail called with unknown head %d", h)
        }
        if h%3 != x%3 {
            t.Fatalf("%d and %d are in the same block", h, x)
        }
        seen++
    })
    if len(heads) != 3 || seen != 30 {
        t.Fatalf("heads=%d seen=%d", len(heads), seen)
    }
    if got := len(p.Blocks()); got != 3 {
        t.Fatalf("Blocks: got %d", got)
    }
}

// ---------------------------------------------------------------------------
// The view: observable properties of the iteration rule
// ---------------------------------------------------------------------------

// The view answers about the partition P_k exactly: a class id observed for
// (level, element) must never change, no matter how far other workers have
// refined in the meantime. This is the black-box counterpart of the snapshot
// regression tests in view_internal_test.go (equivalent states were separated
// when elements of one block were judged against different partitions).
// Class and Equivalent must also agree whenever the view is not stale.
func TestViewSnapshotIsStable(t *testing.T) {
    rng := rand.New(rand.NewSource(8080))
    var checks atomic.Int64
    for round := 0; round < 30; round++ {
        n := 30 + rng.Intn(120)
        d := randomDFA(rng, n, 1+rng.Intn(2), 0.4)

        var mu sync.Mutex
        seen := map[[2]int]partition.ClassID{} // (level, element) -> class
        key := func(v *partition.View[int], s int) partition.Key {
            parts := []uint64{0}
            if d.acc[s] {
                parts[0] = 1
            }
            r := v.Rep()
            for a, succ := range d.delta[s] {
                c, ok := v.Class(succ)
                if !ok {
                    return "" // stale
                }
                mu.Lock()
                k := [2]int{v.Iter(), succ}
                if old, dup := seen[k]; dup && old != c {
                    t.Errorf("class of %d at level %d changed from %d to %d", succ, v.Iter(), old, c)
                }
                seen[k] = c
                mu.Unlock()
                parts = append(parts, uint64(c))

                // Class and Equivalent agree in a non-stale view.
                cr, ok := v.Class(d.delta[r][a])
                if !ok {
                    return ""
                }
                eq := v.Equivalent(succ, d.delta[r][a])
                if _, ok := v.Class(succ); !ok { // Equivalent made the view stale
                    return ""
                }
                if eq != (c == cr) {
                    t.Errorf("level %d: Equivalent(%d,%d)=%v but classes %d,%d", v.Iter(), succ, d.delta[r][a], eq, c, cr)
                }
                checks.Add(1)
            }
            return partition.MakeKey(parts...)
        }

        p := partition.NewParRefinement(ints(n))
        p.RefineKey(key, 8, nil)
        if !reflect.DeepEqual(normalize(n, p.Blocks()), d.mooreReference()) {
            t.Fatalf("round %d: result differs from Moore reference", round)
        }
    }
    if checks.Load() == 0 {
        t.Fatal("the test did not check anything")
    }
}

func TestViewIterStartsAtZero(t *testing.T) {
    minLevel := int64(1 << 30)
    var mu sync.Mutex
    p := partition.NewParRefinement(ints(20))
    p.RefineKey(func(v *partition.View[int], x int) int {
        mu.Lock()
        if int64(v.Iter()) < minLevel {
            minLevel = int64(v.Iter())
        }
        mu.Unlock()
        return x % 2
    }, 2, nil)
    if minLevel != 0 {
        t.Fatalf("the first evaluation must be at level 0, got %d", minLevel)
    }
}

// ---------------------------------------------------------------------------
// Queues: order of the wrappers, checked inside real refinements
// ---------------------------------------------------------------------------

// checkedQueue wraps a queue and verifies that every Pop returns the task that
// the expected policy prescribes among the currently queued tasks. It is used
// under the scheduler's mutex (or by a single goroutine), so it needs no
// locking.
type checkedQueue struct {
    t         *testing.T
    inner     partition.TaskQueue
    pick      func(pending []partition.Task) int // index of the task that must be popped
    rootFirst bool                               // the first task of a real run is at level 0
    pending   []partition.Task
    pops      int
}

func (q *checkedQueue) Len() int { return q.inner.Len() }

func (q *checkedQueue) Push(tk partition.Task) {
    q.inner.Push(tk)
    q.pending = append(q.pending, tk)
}

func (q *checkedQueue) Pop() (partition.Task, bool) {
    tk, ok := q.inner.Pop()
    if !ok {
        if len(q.pending) != 0 {
            q.t.Errorf("Pop reported empty with %d tasks pending", len(q.pending))
        }
        return tk, false
    }
    if q.rootFirst && q.pops == 0 && tk.Level() != 0 {
        q.t.Errorf("the first task must be at level 0, got %d", tk.Level())
    }
    q.pops++
    want := q.pick(q.pending)
    if tk != q.pending[want] {
        q.t.Errorf("popped a task at level %d, policy prescribes level %d", tk.Level(), q.pending[want].Level())
    }
    for i, p := range q.pending { // remove tk (robust after a mismatch)
        if p == tk {
            q.pending = append(q.pending[:i], q.pending[i+1:]...)
            break
        }
    }
    return tk, true
}

func fifoPick(pending []partition.Task) int { return 0 }

// heapPick: lowest level first, FIFO among equal levels.
func heapPick(pending []partition.Task) int {
    best := 0
    for i, p := range pending {
        if p.Level() < pending[best].Level() {
            best = i
        }
    }
    return best
}

// The wrappers behave correctly inside real refinements and still produce the
// right partition. (Real runs push tasks in nearly sorted order, so this does
// not distinguish the policies; TestQueuePolicies does.)
func TestQueueOrderInRealRefinements(t *testing.T) {
    rng := rand.New(rand.NewSource(1234))
    inputs := []dfa{chainDFA(150), cycleCopiesDFA(5, 30)}
    for i := 0; i < 6; i++ {
        inputs = append(inputs, randomDFA(rng, 60+rng.Intn(140), 2, 0.4))
    }
    cases := []struct {
        name string
        new  func() partition.TaskQueue
        pick func([]partition.Task) int
    }{
        {"fifo", partition.NewFIFOQueue, fifoPick},
        {"heap", partition.NewHeapQueue, heapPick},
    }
    for _, c := range cases {
        for i, d := range inputs {
            n := len(d.acc)
            want := d.mooreReference()
            for _, workers := range []int{1, 4, 8} {
                cq := &checkedQueue{t: t, inner: c.new(), pick: c.pick, rootFirst: true}
                p := partition.NewParRefinement(ints(n))
                p.RefineFunc(d.splitFor(), workers, cq)
                if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
                    t.Fatalf("%s/input %d/%d workers: wrong partition", c.name, i, workers)
                }
                if cq.pops == 0 || len(cq.pending) != 0 || cq.Len() != 0 {
                    t.Fatalf("%s/input %d/%d workers: pops=%d pending=%d len=%d",
                        c.name, i, workers, cq.pops, len(cq.pending), cq.Len())
                }
            }
        }
    }
}

// recordingQueue records every pushed task. The recorded tasks are real values
// (opaque, comparable, with a Level), usable to drive a queue directly.
type recordingQueue struct {
    partition.TaskQueue
    tasks []partition.Task
}

func (q *recordingQueue) Push(tk partition.Task) {
    q.TaskQueue.Push(tk)
    q.tasks = append(q.tasks, tk)
}

// TestQueuePolicies drives NewFIFOQueue and NewHeapQueue with real tasks of
// many different levels in a shuffled order. This is deterministic, unlike
// real runs, where tasks arrive in nearly sorted order.
func TestQueuePolicies(t *testing.T) {
    rec := &recordingQueue{TaskQueue: partition.NewHeapQueue()}
    d := chainDFA(120)
    p := partition.NewParRefinement(ints(120))
    p.RefineFunc(d.splitFor(), 1, rec)

    levels := map[int]bool{}
    for _, tk := range rec.tasks {
        levels[tk.Level()] = true
    }
    if len(rec.tasks) < 100 || len(levels) < 10 {
        t.Fatalf("recorded %d tasks on %d levels; too few", len(rec.tasks), len(levels))
    }
    rng := rand.New(rand.NewSource(7))
    shuffled := append([]partition.Task(nil), rec.tasks...)
    rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

    drain := func(q partition.TaskQueue) []partition.Task {
        var out []partition.Task
        for q.Len() > 0 {
            tk, ok := q.Pop()
            if !ok {
                t.Fatal("Pop reported empty although Len > 0")
            }
            out = append(out, tk)
        }
        if _, ok := q.Pop(); ok {
            t.Fatal("empty queue must report false")
        }
        return out
    }

    // FIFO: pops in push order.
    fifo := partition.NewFIFOQueue()
    for _, tk := range shuffled {
        fifo.Push(tk)
    }
    if got := drain(fifo); !reflect.DeepEqual(got, shuffled) {
        t.Fatal("FIFO must pop in push order")
    }

    // Heap: lowest level first, FIFO among equal levels (stable sort).
    heapQ := partition.NewHeapQueue()
    for _, tk := range shuffled {
        heapQ.Push(tk)
    }
    want := append([]partition.Task(nil), shuffled...)
    sort.SliceStable(want, func(i, j int) bool { return want[i].Level() < want[j].Level() })
    if got := drain(heapQ); !reflect.DeepEqual(got, want) {
        t.Fatal("heap must pop the lowest level first, FIFO among equal levels")
    }

    // Interleaved pushes and pops against the reference policies.
    for _, c := range []struct {
        name string
        q    partition.TaskQueue
        pick func([]partition.Task) int
    }{
        {"fifo", partition.NewFIFOQueue(), fifoPick},
        {"heap", partition.NewHeapQueue(), heapPick},
    } {
        cq := &checkedQueue{t: t, inner: c.q, pick: c.pick}
        for step := 0; step < 4000; step++ {
            if rng.Intn(3) > 0 || cq.Len() == 0 {
                cq.Push(shuffled[rng.Intn(len(shuffled))])
            } else {
                cq.Pop()
            }
        }
        for cq.Len() > 0 {
            cq.Pop()
        }
        if len(cq.pending) != 0 {
            t.Fatalf("%s: %d tasks left pending", c.name, len(cq.pending))
        }
    }
}

// Queues built from the generic package can be plugged in directly. The order is
// only a performance knob: even the "wrong" order (deepest level first, which
// maximizes stale aborts) must give the same partition.
func TestCustomGenericQueue(t *testing.T) {
    rng := rand.New(rand.NewSource(555))
    for round := 0; round < 15; round++ {
        n := 50 + rng.Intn(150)
        d := randomDFA(rng, n, 2, 0.4)
        want := d.mooreReference()
        deepest := func() partition.TaskQueue {
            return queue.NewHeap(func(a, b partition.Task) bool { return a.Level() > b.Level() })
        }
        p := partition.NewParRefinement(ints(n))
        p.RefineFunc(d.splitFor(), 4, deepest())
        if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
            t.Fatalf("round %d: RefineFunc with deepest-first queue differs", round)
        }
        p = partition.NewParRefinement(ints(n))
        p.RefineKey(d.keyFor(), 4, deepest())
        if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
            t.Fatalf("round %d: RefineKey with deepest-first queue differs", round)
        }
    }
}

// ---------------------------------------------------------------------------
// DFA minimization (representative variant): differential test against Moore
// ---------------------------------------------------------------------------

func TestDFAMinimizationRandom(t *testing.T) {
    rng := rand.New(rand.NewSource(2024))
    for round := 0; round < 60; round++ {
        n := 2 + rng.Intn(150)
        k := 1 + rng.Intn(3)
        d := randomDFA(rng, n, k, 0.3)
        want := d.mooreReference()
        for _, qf := range queues {
            for _, workers := range []int{1, 2, 8} {
                p := partition.NewParRefinement(ints(n))
                p.RefineFunc(d.splitFor(), workers, qf.new(int64(round)))
                got := normalize(n, p.Blocks())
                if !reflect.DeepEqual(got, want) {
                    t.Fatalf("round %d n=%d k=%d queue=%s workers=%d: partition differs\n got  %v\n want %v",
                        round, n, k, qf.name, workers, got, want)
                }
            }
        }
    }
}

// chainDFA: state i goes to i+1, the last state is accepting and loops. All
// states are pairwise distinguishable; many levels and lagging blocks.
func chainDFA(n int) dfa {
    d := dfa{delta: make([][]int, n), acc: make([]bool, n)}
    for s := 0; s < n; s++ {
        d.delta[s] = []int{min(s+1, n-1)}
    }
    d.acc[n-1] = true
    return d
}

// cycleCopiesDFA: `copies` disjoint copies of the same cycle (many equivalent
// states); the minimal automaton has `cycle` states.
func cycleCopiesDFA(cycle, copies int) dfa {
    n := cycle * copies
    d := dfa{delta: make([][]int, n), acc: make([]bool, n)}
    for c := 0; c < copies; c++ {
        for i := 0; i < cycle; i++ {
            s := c*cycle + i
            d.delta[s] = []int{c*cycle + (i+1)%cycle}
            d.acc[s] = i == 0
        }
    }
    return d
}

func TestDFAChainManyLevels(t *testing.T) {
    const n = 300
    d := chainDFA(n)
    for _, qf := range queues {
        for _, workers := range []int{1, 4, 16} {
            p := partition.NewParRefinement(ints(n))
            p.RefineFunc(d.splitFor(), workers, qf.new(5))
            if p.Count() != n {
                t.Fatalf("%s/%d workers: want %d blocks, got %d", qf.name, workers, n, p.Count())
            }
        }
    }
}

func TestDFAEquivalentCopies(t *testing.T) {
    const cycle, copies = 7, 40
    d := cycleCopiesDFA(cycle, copies)
    n := cycle * copies
    for _, qf := range queues {
        p := partition.NewParRefinement(ints(n))
        p.RefineFunc(d.splitFor(), 6, qf.new(9))
        if p.Count() != cycle {
            t.Fatalf("%s: want %d blocks, got %d", qf.name, cycle, p.Count())
        }
        if !reflect.DeepEqual(normalize(n, p.Blocks()), d.mooreReference()) {
            t.Fatalf("%s: differs from Moore reference", qf.name)
        }
    }
}

func TestRefineFuncAsyncWrapper(t *testing.T) {
    rng := rand.New(rand.NewSource(77))
    n := 120
    d := randomDFA(rng, n, 2, 0.4)
    blocks := collectBlocks(func(head func(int), tail func(int, int)) {
        partition.RefineFuncAsync(head, tail, ints(n), d.splitFor(), 4, partition.NewHeapQueue())
    })
    total := 0
    for _, b := range blocks {
        total += len(b)
    }
    if total != n {
        t.Fatalf("blocks cover %d of %d elements", total, n)
    }
    if !reflect.DeepEqual(normalize(n, blocks), d.mooreReference()) {
        t.Fatal("wrapper result differs from Moore reference")
    }
}

// ---------------------------------------------------------------------------
// Signature grouping (RefineKey)
// ---------------------------------------------------------------------------

func TestMakeKey(t *testing.T) {
    if partition.MakeKey(1, 2) == partition.MakeKey(2, 1) ||
        partition.MakeKey(1, 2) != partition.MakeKey(1, 2) ||
        partition.MakeKey(1) == partition.MakeKey(1, 0) {
        t.Fatal("MakeKey must be injective on sequences")
    }
}

func TestKeyMultiwaySplitInOneRound(t *testing.T) {
    // The key does not depend on the view: the root splits into 5 blocks in its
    // first evaluation, and each block is evaluated once more (clean): 6 tasks.
    for _, workers := range []int{1, 4} {
        p := partition.NewParRefinement(ints(200))
        p.RefineKey(func(_ *partition.View[int], x int) int { return x % 5 }, workers, nil)
        if p.Count() != 5 {
            t.Fatalf("want 5 blocks, got %d", p.Count())
        }
        if p.Evaluations() != 6 {
            t.Fatalf("workers=%d: want 6 evaluations, got %d", workers, p.Evaluations())
        }
        for x := 0; x < 200; x += 7 {
            for y := 0; y < 200; y += 11 {
                if p.Equivalent(x, y) != (x%5 == y%5) {
                    t.Fatalf("Equivalent(%d,%d) wrong", x, y)
                }
            }
        }
    }
}

func TestKeySingleKeyDoesNotSplit(t *testing.T) {
    p := partition.NewParRefinement(ints(30))
    p.RefineKey(func(*partition.View[int], int) int { return 7 }, 3, nil)
    if p.Count() != 1 {
        t.Fatalf("want 1 block, got %d", p.Count())
    }
}

func TestKeyDFAMinimizationRandom(t *testing.T) {
    rng := rand.New(rand.NewSource(4242))
    for round := 0; round < 40; round++ {
        n := 2 + rng.Intn(150)
        k := 1 + rng.Intn(3)
        d := randomDFA(rng, n, k, 0.3)
        want := d.mooreReference()
        for _, qf := range queues {
            for _, workers := range []int{1, 2, 8} {
                p := partition.NewParRefinement(ints(n))
                p.RefineKey(d.keyFor(), workers, qf.new(int64(round)))
                got := normalize(n, p.Blocks())
                if !reflect.DeepEqual(got, want) {
                    t.Fatalf("round %d n=%d k=%d queue=%s workers=%d: partition differs\n got  %v\n want %v",
                        round, n, k, qf.name, workers, got, want)
                }
            }
        }
    }
}

func TestKeyDFAChainAndCopies(t *testing.T) {
    const n = 300
    chain := chainDFA(n)
    const cycle, copies = 7, 40
    cyc := cycleCopiesDFA(cycle, copies)
    m := cycle * copies
    for _, qf := range queues {
        for _, workers := range []int{1, 4, 16} {
            p := partition.NewParRefinement(ints(n))
            p.RefineKey(chain.keyFor(), workers, qf.new(3))
            if p.Count() != n {
                t.Fatalf("chain %s/%d: want %d blocks, got %d", qf.name, workers, n, p.Count())
            }
            p = partition.NewParRefinement(ints(m))
            p.RefineKey(cyc.keyFor(), workers, qf.new(3))
            if p.Count() != cycle || !reflect.DeepEqual(normalize(m, p.Blocks()), cyc.mooreReference()) {
                t.Fatalf("cycles %s/%d: want %d blocks, got %d", qf.name, workers, cycle, p.Count())
            }
        }
    }
}

func TestRefineKeyAsyncWrapper(t *testing.T) {
    rng := rand.New(rand.NewSource(78))
    n := 120
    d := randomDFA(rng, n, 2, 0.4)
    blocks := collectBlocks(func(head func(int), tail func(int, int)) {
        partition.RefineKeyAsync(head, tail, ints(n), d.keyFor(), 4, partition.NewFIFOQueue())
    })
    if !reflect.DeepEqual(normalize(n, blocks), d.mooreReference()) {
        t.Fatal("wrapper result differs from Moore reference")
    }
    called := false
    partition.RefineKeyAsync(func(int) { called = true }, nil, nil, d.keyFor(), 2, nil)
    if called {
        t.Fatal("empty input must not call head")
    }
}

// Both approaches compute the same coarsest partition; grouping needs fewer
// tasks. (The task counts depend on scheduling, so they are only logged.)
func TestKeyAgreesWithFunc(t *testing.T) {
    rng := rand.New(rand.NewSource(31))
    for round := 0; round < 20; round++ {
        n := 50 + rng.Intn(200)
        d := randomDFA(rng, n, 2, 0.5)
        a := partition.NewParRefinement(ints(n))
        a.RefineFunc(d.splitFor(), 4, nil)
        b := partition.NewParRefinement(ints(n))
        b.RefineKey(d.keyFor(), 4, nil)
        if !reflect.DeepEqual(normalize(n, a.Blocks()), normalize(n, b.Blocks())) {
            t.Fatalf("round %d: Func and Key disagree", round)
        }
        if round == 0 {
            t.Logf("n=%d: Func evaluations=%d, Key evaluations=%d", n, a.Evaluations(), b.Evaluations())
        }
    }
}

// ---------------------------------------------------------------------------
// Stress / soak (run with -race, and with -cpu 2,8,16)
// ---------------------------------------------------------------------------

// Repeated runs shake out scheduling races.
func TestStress(t *testing.T) {
    rng := rand.New(rand.NewSource(99))
    n := 400
    d := randomDFA(rng, n, 2, 0.5)
    want := d.mooreReference()
    for i := 0; i < 100; i++ {
        q := queues[i%len(queues)]
        p := partition.NewParRefinement(ints(n))
        p.RefineFunc(d.splitFor(), 8, q.new(int64(i)))
        if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
            t.Fatalf("iteration %d (%s): result differs", i, q.name)
        }
    }
}

// TestSoak repeats many small refinements. Rare scheduling-dependent bugs (torn
// reads, inconsistent snapshots) showed up here about once in 3000 runs.
func TestSoak(t *testing.T) {
    if testing.Short() {
        t.Skip("soak test skipped in -short mode")
    }
    bad := 0
    for seed := int64(1); seed <= 2; seed++ {
        rng := rand.New(rand.NewSource(seed))
        for round := 0; round < 600; round++ {
            n := 20 + rng.Intn(120)
            d := randomDFA(rng, n, 1+rng.Intn(2), 0.3)
            want := d.mooreReference()
            for rep := 0; rep < 5; rep++ {
                p := partition.NewParRefinement(ints(n))
                p.RefineFunc(d.splitFor(), 8, queues[rep%3].new(int64(rep)))
                if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
                    bad++
                }
                p = partition.NewParRefinement(ints(n))
                p.RefineKey(d.keyFor(), 8, queues[rep%3].new(int64(rep)))
                if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
                    bad++
                }
            }
        }
    }
    t.Logf("bad=%d of 12000", bad)
    if bad > 0 {
        t.Fail()
    }
}

// ---------------------------------------------------------------------------
// Benchmarks: compare variants, queues and worker counts.
// ---------------------------------------------------------------------------

func BenchmarkRefine(b *testing.B) {
    rng := rand.New(rand.NewSource(1))
    n := 3000
    d := randomDFA(rng, n, 3, 0.5)
    for _, qf := range queues[:2] {
        for _, workers := range []int{1, 4, 8} {
            b.Run("func/"+qf.name+"/w"+string(rune('0'+workers)), func(b *testing.B) {
                for i := 0; i < b.N; i++ {
                    p := partition.NewParRefinement(ints(n))
                    p.RefineFunc(d.splitFor(), workers, qf.new(1))
                }
            })
            b.Run("key/"+qf.name+"/w"+string(rune('0'+workers)), func(b *testing.B) {
                for i := 0; i < b.N; i++ {
                    p := partition.NewParRefinement(ints(n))
                    p.RefineKey(d.keyFor(), workers, qf.new(1))
                }
            })
        }
    }
}
