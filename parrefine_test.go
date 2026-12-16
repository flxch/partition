package partition

import (
    "math/rand"
    "reflect"
    "sort"
    "testing"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// randomQueue pops in random order. Any order must give the same partition.
type randomQueue struct {
    rng *rand.Rand
    buf []Task
}

func newRandomQueue(seed int64) TaskQueue { return &randomQueue{rng: rand.New(rand.NewSource(seed))} }
func (q *randomQueue) Len() int           { return len(q.buf) }
func (q *randomQueue) Push(t Task)        { q.buf = append(q.buf, t) }
func (q *randomQueue) Pop() (Task, bool) {
    if len(q.buf) == 0 {
        return Task{}, false
    }
    i := q.rng.Intn(len(q.buf))
    t := q.buf[i]
    q.buf[i] = q.buf[len(q.buf)-1]
    q.buf = q.buf[:len(q.buf)-1]
    return t, true
}

type queueFactory struct {
    name string
    new  func(seed int64) TaskQueue
}

var queues = []queueFactory{
    {"fifo", func(int64) TaskQueue { return NewFIFOQueue() }},
    {"heap", func(int64) TaskQueue { return NewHeapQueue() }},
    {"random", newRandomQueue},
    {"nil(default)", func(int64) TaskQueue { return nil }},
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

// splitFor is the split predicate for DFA minimization. The view enforces the
// level rule, so the predicate itself stays naive.
func (d dfa) splitFor() func(*View[int], int) bool {
    return func(v *View[int], s int) bool {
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
func (d dfa) keyFor() func(*View[int], int) Key {
    return func(v *View[int], s int) Key {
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
        return MakeKey(parts...)
    }
}

// ---------------------------------------------------------------------------
// Basic behaviour
// ---------------------------------------------------------------------------

func TestEmptyInput(t *testing.T) {
    called := false
    RefineFuncAsync(func(int) { called = true }, func(int, int) { called = true },
        nil, func(*View[int], int) bool { return true }, 4, nil)
    if called {
        t.Fatal("head/tail must not be called for empty input")
    }
}

func TestSingleElement(t *testing.T) {
    var heads []int
    RefineFuncAsync(func(x int) { heads = append(heads, x) }, nil, []int{42},
        func(*View[int], int) bool { t.Fatal("predicate must not run for a singleton"); return false }, 2, nil)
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
    NewParRefinement([]int{1, 2, 2})
}

func TestNoSplit(t *testing.T) {
    for _, qf := range queues {
        t.Run(qf.name, func(t *testing.T) {
            p := NewParRefinement(ints(50))
            p.RefineFunc(func(*View[int], int) bool { return false }, 4, qf.new(1))
            if p.Count() != 1 {
                t.Fatalf("want 1 block, got %d", p.Count())
            }
        })
    }
}

func TestAlwaysTrueDoesNotSplit(t *testing.T) {
    // Documented semantics: "true for every element" is no split.
    p := NewParRefinement(ints(20))
    p.RefineFunc(func(*View[int], int) bool { return true }, 4, nil)
    if p.Count() != 1 {
        t.Fatalf("want 1 block, got %d", p.Count())
    }
}

func TestSplitByResidue(t *testing.T) {
    // The predicate depends only on the element: classes are residues mod 5.
    for _, qf := range queues {
        for _, workers := range []int{1, 3, 8} {
            t.Run(qf.name, func(t *testing.T) {
                p := NewParRefinement(ints(200))
                p.RefineFunc(func(v *View[int], x int) bool { return x%5 != v.Rep()%5 }, workers, qf.new(7))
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

func TestApplyHeadTail(t *testing.T) {
    p := NewParRefinement(ints(30))
    p.RefineFunc(func(v *View[int], x int) bool { return x%3 != v.Rep()%3 }, 2, nil)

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
// View: the iteration rule
// ---------------------------------------------------------------------------

func TestViewIterationRule(t *testing.T) {
    p := NewParRefinement(ints(4)) // root block at level 0
    root := p.hooks[0].Load()

    // A task at level 0 may look at the level-0 block.
    v0 := &View[int]{p: p, blk: root, iter: 0}
    if !v0.Equivalent(0, 1) || v0.stale {
        t.Fatal("level 0 may read a level-0 block")
    }

    // A task at level 1 must not read a level-0 block: stale + false.
    v1 := &View[int]{p: p, blk: root, iter: 1}
    if v1.Equivalent(0, 1) || !v1.stale {
        t.Fatal("level 1 reading a level-0 block must be stale")
    }
    if v1.Equivalent(0, 0) {
        t.Fatal("a stale view must answer negatively")
    }

    // A block that is further along may be read.
    root.iter.Store(2)
    v1 = &View[int]{p: p, blk: root, iter: 1}
    if !v1.Equivalent(0, 1) || v1.stale {
        t.Fatal("level 1 may read a level-2 block")
    }
}

// The view answers about P_k exactly, even if blocks have been refined further.
func TestViewReadsLevelSnapshot(t *testing.T) {
    p := NewParRefinement(ints(4))
    root := p.hooks[0].Load()
    // Simulate: at level 0 the root was split into {0,1} (root) and {2,3} (nb);
    // at level 1 nb was split into {2} (nb) and {3} (nb2).
    nb := p.splitBlock(root, 0, []int{2, 3}, []int{0, 1})
    nb2 := p.splitBlock(nb, 1, []int{3}, []int{2})
    if root.iter.Load() != 1 || nb.iter.Load() != finalIter || nb2.iter.Load() != finalIter {
        t.Fatalf("unexpected levels %d %d %d", root.iter.Load(), nb.iter.Load(), nb2.iter.Load())
    }
    rootV := func(k int32) *View[int] { return &View[int]{p: p, blk: root, iter: k} }

    // P_0 = {0123}: everything is equivalent although 2 and 3 are separated now.
    if v := rootV(0); !v.Equivalent(2, 3) || !v.Equivalent(0, 3) || v.stale {
        t.Fatal("P_0 must see one block")
    }
    // P_1 = {01}{23}: 2 and 3 are still equivalent, 0 and 2 are not.
    if v := rootV(1); !v.Equivalent(2, 3) || v.Equivalent(0, 2) || v.stale {
        t.Fatal("P_1 must see {01}{23}")
    }
    // P_2 = {01}{2}{3}. The block {0,1} must have completed round 1 first.
    v := rootV(2)
    if v.Equivalent(0, 1) || !v.stale {
        t.Fatal("P_2 is not known for a level-1 block: must be stale")
    }
    root.iter.Store(2)
    if v := rootV(2); v.Equivalent(2, 3) || v.Equivalent(0, 2) || !v.Equivalent(0, 1) || v.stale {
        t.Fatal("P_2 must see {01}{2}{3}")
    }
}

// A block pointer loaded long ago must not be combined with a fresh one: x may
// have left the block in between (torn read), which used to yield a wrong
// "same block" answer.
func TestViewTornRead(t *testing.T) {
    p := NewParRefinement(ints(4))
    root := p.hooks[0].Load()
    staleX := p.hooks[0].Load() // reader loads x=0's block (root) ...
    // ... then x=0 and 1 are split off at level 0, and root continues with {2,3}
    // at levels 1 and 2.
    nb := p.splitBlock(root, 0, []int{0, 1}, []int{2, 3})
    root.iter.Store(2)
    nb.iter.Store(2)

    v := &View[int]{p: p, blk: root, iter: 2}
    // ... and the reader loads y=2's block, which is root again.
    if v.same(0, 2, staleX, p.hooks[2].Load()) || !v.stale {
        t.Fatal("a torn read must make the view stale, not answer \"same block\"")
    }
    // Without the stale pointer the answer is "different blocks" (P_2).
    v = &View[int]{p: p, blk: root, iter: 2}
    if v.Equivalent(0, 2) || v.stale {
        t.Fatal("0 and 2 are in different blocks of P_2")
    }
}

func TestViewUntracked(t *testing.T) {
    p := NewParRefinement(ints(3))
    v := &View[int]{p: p, blk: p.hooks[0].Load(), iter: 0}
    if v.Equivalent(0, 99) || v.Equivalent(98, 99) {
        t.Fatal("untracked elements are never equivalent")
    }
    if v.stale {
        t.Fatal("untracked elements must not make the view stale")
    }
}

func TestViewRep(t *testing.T) {
    p := NewParRefinement([]string{"a", "b", "c"})
    v := &View[string]{p: p, blk: p.hooks[0].Load()}
    if v.Rep() != "a" {
        t.Fatalf("Rep = %q", v.Rep())
    }
}

func TestNextIter(t *testing.T) {
    if nextIter(3, 1) != finalIter || nextIter(3, 0) != finalIter || nextIter(3, 2) != 4 {
        t.Fatal("nextIter wrong")
    }
}

// ---------------------------------------------------------------------------
// Queues
// ---------------------------------------------------------------------------

func TestFIFOQueueOrder(t *testing.T) {
    q := NewFIFOQueue()
    for i := 0; i < 500; i++ { // enough to trigger compaction
        q.Push(Task{level: int32(i)})
    }
    for i := 0; i < 500; i++ {
        tk, ok := q.Pop()
        if !ok || tk.Level() != i {
            t.Fatalf("pop %d: got %d ok=%v", i, tk.Level(), ok)
        }
        if i%100 == 0 {
            q.Push(Task{level: int32(1000 + i)})
        }
    }
    var rest []int
    for q.Len() > 0 {
        tk, _ := q.Pop()
        rest = append(rest, tk.Level())
    }
    if !reflect.DeepEqual(rest, []int{1000, 1100, 1200, 1300, 1400}) {
        t.Fatalf("rest = %v", rest)
    }
    if _, ok := q.Pop(); ok {
        t.Fatal("empty queue must report false")
    }
}

func TestHeapQueueOrder(t *testing.T) {
    q := NewHeapQueue()
    rng := rand.New(rand.NewSource(1))
    var levels []int
    for i := 0; i < 300; i++ {
        l := rng.Intn(10)
        levels = append(levels, l)
        q.Push(Task{level: int32(l)})
    }
    sort.Ints(levels)
    for i, want := range levels {
        tk, ok := q.Pop()
        if !ok || tk.Level() != want {
            t.Fatalf("pop %d: got %d want %d", i, tk.Level(), want)
        }
    }
    if _, ok := q.Pop(); ok {
        t.Fatal("empty queue must report false")
    }
}

func TestHeapQueueFIFOAmongEqualLevels(t *testing.T) {
    q := NewHeapQueue()
    blocks := make([]*pblock, 20)
    for i := range blocks {
        blocks[i] = &pblock{}
        q.Push(Task{level: 3, blk: blocks[i]})
    }
    for i := range blocks {
        tk, _ := q.Pop()
        if tk.blk != blocks[i] {
            t.Fatalf("ties must be FIFO (position %d)", i)
        }
    }
}

// ---------------------------------------------------------------------------
// DFA minimization: differential test against sequential Moore refinement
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
                p := NewParRefinement(ints(n))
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

// A long chain forces many levels and lagging blocks: state i goes to i+1, the
// last state is accepting and loops. All states are pairwise distinguishable.
func TestDFAChainManyLevels(t *testing.T) {
    const n = 300
    d := dfa{delta: make([][]int, n), acc: make([]bool, n)}
    for s := 0; s < n; s++ {
        d.delta[s] = []int{min(s+1, n-1)}
    }
    d.acc[n-1] = true
    for _, qf := range queues {
        for _, workers := range []int{1, 4, 16} {
            p := NewParRefinement(ints(n))
            p.RefineFunc(d.splitFor(), workers, qf.new(5))
            if p.Count() != n {
                t.Fatalf("%s/%d workers: want %d blocks, got %d", qf.name, workers, n, p.Count())
            }
        }
    }
}

// Many equivalent states: states form k copies of the same cycle.
func TestDFAEquivalentCopies(t *testing.T) {
    const cycle, copies = 7, 40
    n := cycle * copies
    d := dfa{delta: make([][]int, n), acc: make([]bool, n)}
    for c := 0; c < copies; c++ {
        for i := 0; i < cycle; i++ {
            s := c*cycle + i
            d.delta[s] = []int{c*cycle + (i+1)%cycle}
            d.acc[s] = i == 0
        }
    }
    for _, qf := range queues {
        p := NewParRefinement(ints(n))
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
        RefineFuncAsync(head, tail, ints(n), d.splitFor(), 4, NewHeapQueue())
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

// Repeated runs shake out scheduling races (run with -race).
func TestStress(t *testing.T) {
    rng := rand.New(rand.NewSource(99))
    n := 400
    d := randomDFA(rng, n, 2, 0.5)
    want := d.mooreReference()
    for i := 0; i < 100; i++ {
        q := queues[i%len(queues)]
        p := NewParRefinement(ints(n))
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
                p := NewParRefinement(ints(n))
                p.RefineFunc(d.splitFor(), 8, queues[rep%3].new(int64(rep)))
                if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
                    bad++
                }
                p = NewParRefinement(ints(n))
                RefineKey(p, d.keyFor(), 8, queues[rep%3].new(int64(rep)))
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
// Signature grouping (RefineKey)
// ---------------------------------------------------------------------------

func TestMakeKey(t *testing.T) {
    if MakeKey(1, 2) == MakeKey(2, 1) || MakeKey(1, 2) != MakeKey(1, 2) || MakeKey(1) == MakeKey(1, 0) {
        t.Fatal("MakeKey must be injective on sequences")
    }
}

func TestKeyMultiwaySplitInOneRound(t *testing.T) {
    // The key does not depend on the view: the root splits into 5 blocks in its
    // first evaluation, and each block is evaluated once more (clean): 6 tasks.
    for _, workers := range []int{1, 4} {
        p := NewParRefinement(ints(200))
        RefineKey(p, func(_ *View[int], x int) int { return x % 5 }, workers, nil)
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
    p := NewParRefinement(ints(30))
    RefineKey(p, func(*View[int], int) int { return 7 }, 3, nil)
    if p.Count() != 1 {
        t.Fatalf("want 1 block, got %d", p.Count())
    }
}

func TestKeyRepresentativeKeepsBlockIdentity(t *testing.T) {
    p := NewParRefinement(ints(10))
    root := p.hooks[0].Load()
    RefineKey(p, func(_ *View[int], x int) int { return x % 2 }, 1, nil)
    if p.hooks[0].Load() != root || p.hooks[2].Load() != root || p.hooks[1].Load() == root {
        t.Fatal("the group of the first member must keep the block")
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
                p := NewParRefinement(ints(n))
                RefineKey(p, d.keyFor(), workers, qf.new(int64(round)))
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
    // chain: all states pairwise distinguishable
    const n = 300
    chain := dfa{delta: make([][]int, n), acc: make([]bool, n)}
    for s := 0; s < n; s++ {
        chain.delta[s] = []int{min(s+1, n-1)}
    }
    chain.acc[n-1] = true
    // copies of a cycle: many equivalent states
    const cycle, copies = 7, 40
    m := cycle * copies
    cyc := dfa{delta: make([][]int, m), acc: make([]bool, m)}
    for c := 0; c < copies; c++ {
        for i := 0; i < cycle; i++ {
            s := c*cycle + i
            cyc.delta[s] = []int{c*cycle + (i+1)%cycle}
            cyc.acc[s] = i == 0
        }
    }
    for _, qf := range queues {
        for _, workers := range []int{1, 4, 16} {
            p := NewParRefinement(ints(n))
            RefineKey(p, chain.keyFor(), workers, qf.new(3))
            if p.Count() != n {
                t.Fatalf("chain %s/%d: want %d blocks, got %d", qf.name, workers, n, p.Count())
            }
            p = NewParRefinement(ints(m))
            RefineKey(p, cyc.keyFor(), workers, qf.new(3))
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
        RefineKeyAsync(head, tail, ints(n), d.keyFor(), 4, NewFIFOQueue())
    })
    if !reflect.DeepEqual(normalize(n, blocks), d.mooreReference()) {
        t.Fatal("wrapper result differs from Moore reference")
    }
    called := false
    RefineKeyAsync(func(int) { called = true }, nil, nil, d.keyFor(), 2, nil)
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
        a := NewParRefinement(ints(n))
        a.RefineFunc(d.splitFor(), 4, nil)
        b := NewParRefinement(ints(n))
        RefineKey(b, d.keyFor(), 4, nil)
        if !reflect.DeepEqual(normalize(n, a.Blocks()), normalize(n, b.Blocks())) {
            t.Fatalf("round %d: Func and Key disagree", round)
        }
        if round == 0 {
            t.Logf("n=%d: Func evaluations=%d, Key evaluations=%d", n, a.Evaluations(), b.Evaluations())
        }
    }
}

func TestViewClass(t *testing.T) {
    p := NewParRefinement(ints(4))
    root := p.hooks[0].Load()
    // Level 0: root split into {0,1} and {2,3}; level 1: {2,3} into {2}, {3}.
    nb := p.splitBlock(root, 0, []int{2, 3}, []int{0, 1})
    nb2 := p.splitBlock(nb, 1, []int{3}, []int{2})
    root.iter.Store(2)
    _ = nb2
    cls := func(k int32, x int) (ClassID, bool) {
        v := &View[int]{p: p, blk: root, iter: k}
        return v.Class(x)
    }
    same := func(k int32, x, y int) bool {
        cx, ok1 := cls(k, x)
        cy, ok2 := cls(k, y)
        if !ok1 || !ok2 {
            t.Fatalf("level %d: class of %d or %d unknown", k, x, y)
        }
        return cx == cy
    }
    if !same(0, 0, 3) || !same(0, 2, 3) {
        t.Fatal("P_0 has a single class")
    }
    if !same(1, 2, 3) || same(1, 0, 2) || !same(1, 0, 1) {
        t.Fatal("P_1 must be {01}{23}")
    }
    if same(2, 2, 3) || same(2, 0, 2) || !same(2, 0, 1) {
        t.Fatal("P_2 must be {01}{2}{3}")
    }
    // Class agrees with Equivalent.
    for k := int32(0); k <= 2; k++ {
        for x := 0; x < 4; x++ {
            for y := 0; y < 4; y++ {
                v := &View[int]{p: p, blk: root, iter: k}
                if v.Equivalent(x, y) != same(k, x, y) {
                    t.Fatalf("level %d: Class and Equivalent disagree on %d,%d", k, x, y)
                }
            }
        }
    }
    // Too old: level 3 is not known for the block {0,1} (level 2).
    v := &View[int]{p: p, blk: root, iter: 3}
    if _, ok := v.Class(0); ok || !v.stale {
        t.Fatal("a block that has not reached the level must make the view stale")
    }
    // Untracked elements have no class and do not make the view stale.
    v = &View[int]{p: p, blk: root, iter: 0}
    if _, ok := v.Class(99); ok || v.stale {
        t.Fatal("untracked element")
    }
}

func TestViewClassTornRead(t *testing.T) {
    p := NewParRefinement(ints(4))
    root := p.hooks[0].Load()
    loaded := p.hooks[0].Load()                           // reader loads x=0's block (root) ...
    nb := p.splitBlock(root, 0, []int{0, 1}, []int{2, 3}) // ... x=0 leaves it
    root.iter.Store(2)
    nb.iter.Store(2)
    v := &View[int]{p: p, blk: root, iter: 2}
    if _, ok := v.classOf(0, loaded); ok || !v.stale {
        t.Fatal("a stale block pointer must not yield a class")
    }
    v = &View[int]{p: p, blk: root, iter: 2}
    c0, ok0 := v.Class(0)
    c2, ok2 := v.Class(2)
    if !ok0 || !ok2 || c0 == c2 {
        t.Fatal("0 and 2 are in different classes of P_2")
    }
}

// ---------------------------------------------------------------------------
// Benchmarks: compare queues and worker counts on a costly predicate.
// ---------------------------------------------------------------------------

func BenchmarkRefineDFA(b *testing.B) {
    rng := rand.New(rand.NewSource(1))
    n := 3000
    d := randomDFA(rng, n, 3, 0.5)
    for _, qf := range queues[:2] {
        for _, workers := range []int{1, 4, 8} {
            b.Run("func/"+qf.name+"/w"+string(rune('0'+workers)), func(b *testing.B) {
                b.ReportAllocs()
                b.SetBytes(int64(b.N))

                b.ResetTimer()
                for i := 0; i < b.N; i++ {
                    p := NewParRefinement(ints(n))
                    p.RefineFunc(d.splitFor(), workers, qf.new(1))
                }
            })
            b.Run("key/"+qf.name+"/w"+string(rune('0'+workers)), func(b *testing.B) {
                b.ReportAllocs()
                b.SetBytes(int64(b.N))

                b.ResetTimer()
                for i := 0; i < b.N; i++ {
                    p := NewParRefinement(ints(n))
                    RefineKey(p, d.keyFor(), workers, qf.new(1))
                }
            })
        }
    }
}
