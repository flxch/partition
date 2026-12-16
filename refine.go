package partition

import (
    "runtime"
    "sync"
    "sync/atomic"
)


// Refinement represents a partition over a set of elements of type T,
// supporting iterative refinement by subsets, predicates, and multi-way
// classifiers evaluated against a block's representative element.
type Refinement[T comparable] struct {
    // Number of refinement steps performed so far.
    steps int
    // Number of blocks currently active in the partition.
    blocks int
    // True when elements are dense integers 0..len(items)-1.
    dense bool
    // Slice of blocks indexed by internal element index.
    hooks []*block[T]
    // Optional index lookup for non-dense element types.
    index func(T) int
    // Slice of elements indexed by internal element index.
    items []T
    // Recycled blocks available for reuse.
    pool []*block[T]
    // Reusable scratch slice for multi-way splitting.
    buckets []splitBucket[T]
    // Reusable scratch buffer for parallel evaluation.
    marks []int
}

type block[T comparable] struct {
    // Number of elements currently in this block.
    count int
    // Target block created during a binary split in the current step.
    split *block[T]
    // Representative element of the block for comparison functions.
    rep T
    // Step in which rep was snapshotted.
    repStep int
    // First visited element recorded by Apply or Roots.
    first T
    // Step in which split or first was last updated.
    valid int
}

type splitBucket[T comparable] struct {
    origin *block[T]
    key    int
    step   int
    blk    *block[T]
}

// NewRefinement returns a partition with a single block containing all elems.
func NewRefinement[T comparable](elems ...T) *Refinement[T] {
    n := len(elems)
    if n == 0 {
        return &Refinement[T]{
            index: func(T) int { return -1 },
        }
    }

    m := make(map[T]int, n)
    p := &Refinement[T]{
        blocks: 1,
        hooks:  make([]*block[T], n),
        items:  make([]T, n),
        index: func(v T) int {
            if idx, ok := m[v]; ok {
                return idx
            }
            return -1
        },
    }

    b := p.newBlock(n, elems[0], 0)
    for i, v := range elems {
        m[v] = i
        p.items[i] = v
        p.hooks[i] = b
    }
    return p
}

// NewRefinementInt returns a partition optimized for contiguous integer
// elements 0 through n-1, bypassing map lookups and index closures.
func NewRefinementInt(n int) *Refinement[int] {
    if n <= 0 {
        return &Refinement[int]{
            dense: true,
            index: func(int) int { return -1 },
        }
    }

    p := &Refinement[int]{
        blocks: 1,
        dense:  true,
        hooks:  make([]*block[int], n),
        items:  make([]int, n),
        index: func(v int) int {
            if v >= 0 && v < n {
                return v
            }
            return -1
        },
    }

    b := p.newBlock(n, 0, 0)
    for i := 0; i < n; i++ {
        p.items[i] = i
        p.hooks[i] = b
    }
    return p
}

func (p *Refinement[T]) indexOf(v T) int {
    if p.dense {
        idx := any(v).(int)
        if idx >= 0 && idx < len(p.items) {
            return idx
        }
        return -1
    }
    if p.index == nil {
        return -1
    }
    return p.index(v)
}

// Len returns the number of elements over which the partition is defined.
func (p *Refinement[T]) Len() int {
    return len(p.items)
}

// Count returns the current number of blocks in the partition.
func (p *Refinement[T]) Count() int {
    return p.blocks
}

// Size returns the size of the block containing v, or 0 if v is not tracked.
func (p *Refinement[T]) Size(v T) int {
    idx := p.indexOf(v)
    if idx < 0 {
        return 0
    }
    b := p.hooks[idx]
    if b == nil {
        return 1
    }
    return b.count
}

// Reset collapses all tracked elements back into a single block and resets
// the step counter.
func (p *Refinement[T]) Reset() {
    n := len(p.items)
    if n == 0 {
        p.steps = 0
        p.blocks = 0
        return
    }

    for _, c := range p.hooks {
        if c != nil {
            p.recycleBlock(c)
        }
    }

    b := p.newBlock(n, p.items[0], 0)
    for i := range p.hooks {
        p.hooks[i] = b
    }
    p.blocks = 1
    p.steps = 0
}

func (p *Refinement[T]) next() {
    p.steps++
}

func (p *Refinement[T]) blockRep(b *block[T], step int) T {
    if b.repStep != step {
        b.repStep = step
    }
    return b.rep
}

// Refine refines the partition iteratively using the provided splitter slices.
func Refine[T comparable](head func(T), tail func(T, T), elems []T, splits ...[]T) {
    if len(elems) == 0 {
        return
    }
    p := NewRefinement(elems...)
    for _, s := range splits {
        p.Refine(s)
    }
    p.Apply(head, tail)
}

// RefinePred iteratively refines the partition using pred(step, elem, rep)
// until a full pass produces no changes.
func RefinePred[T comparable](head func(T), tail func(T, T), elems []T, pred func(step int, elem, rep T) bool) {
    if len(elems) == 0 {
        return
    }
    p := NewRefinement(elems...)
    for {
        step := p.steps + 1
        if !p.RefinePred(func(elem, rep T) bool {
            return pred(step, elem, rep)
        }) {
            break
        }
    }
    p.Apply(head, tail)
}

// RefineMulti iteratively refines the partition using classify(step, elem, rep)
// until a full pass produces no changes.
func RefineMulti[T comparable](head func(T), tail func(T, T), elems []T, classify func(step int, elem, rep T) int) {
    if len(elems) == 0 {
        return
    }
    p := NewRefinement(elems...)
    for {
        step := p.steps + 1
        if !p.RefineMulti(func(elem, rep T) int {
            return classify(step, elem, rep)
        }) {
            break
        }
    }
    p.Apply(head, tail)
}

// Refine splits blocks according to the elements present in s.
func (p *Refinement[T]) Refine(s []T) bool {
    p.next()
    changed := false
    for _, v := range s {
        if idx := p.indexOf(v); idx >= 0 {
            if b := p.hooks[idx]; b != nil {
                if p.splitByElem(idx, b) {
                    changed = true
                }
            }
        }
    }
    return changed
}

func (p *Refinement[T]) splitByElem(idx int, b *block[T]) bool {
    if b.count <= 1 {
        return false
    }
    if b.valid == p.steps {
        b.split.count++
        p.hooks[idx] = b.split
        b.count--
        if b.count == 0 {
            p.recycleBlock(b)
        }
        return true
    }

    v := p.items[idx]
    b.valid = p.steps
    b.split = p.newBlock(1, v, p.steps)
    p.hooks[idx] = b.split
    b.count--
    p.blocks++
    return true
}

// RefinePred performs one refinement step, moving elements where f(elem, rep)
// returns true into a new block for that step. Returns true if any split occurred.
func (p *Refinement[T]) RefinePred(f func(elem, rep T) bool) bool {
    p.next()
    step := p.steps
    changed := false

    for idx, b := range p.hooks {
        if b == nil || b.count <= 1 {
            continue
        }
        v := p.items[idx]
        rep := p.blockRep(b, step)
        if !f(v, rep) {
            continue
        }

        if b.valid == step {
            b.split.count++
            p.hooks[idx] = b.split
            b.count--
            if b.count == 0 {
                p.recycleBlock(b)
            }
        } else {
            b.valid = step
            b.split = p.newBlock(1, v, step)
            p.hooks[idx] = b.split
            b.count--
            p.blocks++
        }
        changed = true
    }

    return changed
}

// RefineMulti performs one multi-way refinement step using f(elem, rep) int.
// Returning 0 keeps the element in its current block; non-zero keys group
// elements into distinct sub-blocks per (original block, step, key).
func (p *Refinement[T]) RefineMulti(f func(elem, rep T) int) bool {
    p.next()
    step := p.steps
    changed := false
    p.buckets = p.buckets[:0]

    for idx, b := range p.hooks {
        if b == nil || b.count <= 1 {
            continue
        }
        v := p.items[idx]
        rep := p.blockRep(b, step)
        key := f(v, rep)
        if key == 0 {
            continue
        }

        target := p.lookupBucket(b, key, step)
        if target == nil {
            target = p.newBlock(1, v, step)
            p.buckets = append(p.buckets, splitBucket[T]{
                origin: b,
                key:    key,
                step:   step,
                blk:    target,
            })
            p.blocks++
        } else {
            target.count++
        }

        p.hooks[idx] = target
        b.count--
        if b.count == 0 {
            p.recycleBlock(b)
        }
        changed = true
    }

    return changed
}

func (p *Refinement[T]) lookupBucket(origin *block[T], key, step int) *block[T] {
    for i := range p.buckets {
        sb := &p.buckets[i]
        if sb.step == step && sb.origin == origin && sb.key == key {
            return sb.blk
        }
    }
    return nil
}

// Apply invokes head for one element in each block and tail(first, elem) for
// remaining elements in multi-element blocks.
func (p *Refinement[T]) Apply(head func(T), tail func(T, T)) {
    p.next()
    for idx, b := range p.hooks {
        v := p.items[idx]
        switch {
        case b == nil || b.count <= 1:
            if head != nil {
                head(v)
            }
        case b.valid < p.steps:
            if head != nil {
                head(v)
            }
            b.valid = p.steps
            b.first = v
        case tail != nil:
            tail(b.first, v)
        }
    }
}

// Equivalent reports whether x and y belong to the same tracked block.
func (p *Refinement[T]) Equivalent(x, y T) bool {
    ix := p.indexOf(x)
    if ix < 0 {
        return false
    }
    iy := p.indexOf(y)
    if iy < 0 {
        return false
    }
    if x == y {
        return true
    }
    hx := p.hooks[ix]
    hy := p.hooks[iy]
    return hx != nil && hy != nil && hx == hy
}

// Elems returns the underlying slice of tracked elements.
func (p *Refinement[T]) Elems() []T {
    return p.items
}

// RootElems returns one representative element per block.
func (p *Refinement[T]) RootElems() []T {
    r := make([]T, 0, p.blocks)
    p.Apply(func(e T) { r = append(r, e) }, nil)
    return r
}

// BlockElems returns all elements belonging to the block containing x, or nil
// if x is not tracked.
func (p *Refinement[T]) BlockElems(x T) []T {
    idx := p.indexOf(x)
    if idx < 0 {
        return nil
    }
    b := p.hooks[idx]
    if b == nil || b.count <= 1 {
        return []T{x}
    }

    r := make([]T, 0, b.count)
    for i, c := range p.hooks {
        if c == b {
            r = append(r, p.items[i])
            if len(r) == b.count {
                break
            }
        }
    }
    return r
}

// Roots returns an iterator yielding one element per block.
func (p *Refinement[T]) Roots() func(yield func(T) bool) {
    p.next()
    return func(yield func(T) bool) {
        for idx, b := range p.hooks {
            v := p.items[idx]
            switch {
            case b == nil || b.count <= 1:
                if !yield(v) {
                    return
                }
            case b.valid < p.steps:
                if !yield(v) {
                    return
                }
                b.valid = p.steps
                b.first = v
            }
        }
    }
}

// Block returns an iterator yielding all elements in the block containing x.
func (p *Refinement[T]) Block(x T) func(yield func(T) bool) {
    return func(yield func(T) bool) {
        idx := p.indexOf(x)
        if idx < 0 {
            return
        }
        b := p.hooks[idx]
        if b == nil || b.count <= 1 {
            _ = yield(x)
            return
        }

        found := 0
        for i, c := range p.hooks {
            if c == b {
                if !yield(p.items[i]) {
                    return
                }
                found++
                if found == b.count {
                    break
                }
            }
        }
    }
}

func (p *Refinement[T]) newBlock(count int, rep T, repStep int) *block[T] {
    if len(p.pool) == 0 {
        return &block[T]{
            count:   count,
            rep:     rep,
            repStep: repStep,
        }
    }

    b := p.pool[len(p.pool)-1]
    p.pool = p.pool[:len(p.pool)-1]
    b.count = count
    b.split = nil
    b.rep = rep
    b.repStep = repStep
    b.valid = 0
    return b
}

func (p *Refinement[T]) recycleBlock(b *block[T]) {
    var zero T
    b.count = 0
    b.split = nil
    b.rep = zero
    b.repStep = 0
    b.first = zero
    b.valid = 0
    p.pool = append(p.pool, b)
}

func (p *Refinement[T]) ensureMarks() []int {
    n := len(p.items)
    if cap(p.marks) < n {
        p.marks = make([]int, n)
    } else {
        p.marks = p.marks[:n]
        clear(p.marks)
    }
    return p.marks
}

// RefinePredPar evaluates pred(step, elem, rep) concurrently over the current
// partition snapshot, then applies the resulting splits sequentially.
func RefinePredPar[T comparable](head func(T), tail func(T, T), elems []T, pred func(step int, elem, rep T) bool, workers int) {
    if len(elems) == 0 {
        return
    }
    p := NewRefinement(elems...)
    for {
        step := p.steps + 1
        if !p.RefinePredPar(func(elem, rep T) bool {
            return pred(step, elem, rep)
        }, workers) {
            break
        }
    }
    p.Apply(head, tail)
}

// RefinePredPar performs one parallel predicate refinement step.
func (p *Refinement[T]) RefinePredPar(f func(elem, rep T) bool, workers int) bool {
    p.next()
    step := p.steps
    marks := p.ensureMarks()

    // Snapshot block representatives before concurrent evaluation.
    for _, b := range p.hooks {
        if b != nil && b.count > 1 {
            _ = p.blockRep(b, step)
        }
    }

    var anyMarked atomic.Bool
    parallelFor(len(p.items), workers, func(lo, hi int) {
        for i := lo; i < hi; i++ {
            b := p.hooks[i]
            if b != nil && b.count > 1 {
                if f(p.items[i], b.rep) {
                    marks[i] = 1
                    anyMarked.Store(true)
                }
            }
        }
    })

    if !anyMarked.Load() {
        return false
    }

    for idx, m := range marks {
        if m == 0 {
            continue
        }
        b := p.hooks[idx]
        if b == nil || b.count <= 1 {
            continue
        }
        if b.valid == step {
            b.split.count++
            p.hooks[idx] = b.split
            b.count--
            if b.count == 0 {
                p.recycleBlock(b)
            }
        } else {
            b.valid = step
            b.split = p.newBlock(1, p.items[idx], step)
            p.hooks[idx] = b.split
            b.count--
            p.blocks++
        }
    }

    return true
}

// RefineMultiPar evaluates classify(step, elem, rep) concurrently over the
// current partition snapshot, then applies multi-way splits sequentially.
func RefineMultiPar[T comparable](head func(T), tail func(T, T), elems []T, classify func(step int, elem, rep T) int, workers int) {
    if len(elems) == 0 {
        return
    }
    p := NewRefinement(elems...)
    for {
        step := p.steps + 1
        if !p.RefineMultiPar(func(elem, rep T) int {
            return classify(step, elem, rep)
        }, workers) {
            break
        }
    }
    p.Apply(head, tail)
}

// RefineMultiPar performs one parallel multi-way refinement step.
func (p *Refinement[T]) RefineMultiPar(f func(elem, rep T) int, workers int) bool {
    p.next()
    step := p.steps
    marks := p.ensureMarks()

    for _, b := range p.hooks {
        if b != nil && b.count > 1 {
            _ = p.blockRep(b, step)
        }
    }

    var anyNonZero atomic.Bool
    parallelFor(len(p.items), workers, func(lo, hi int) {
        for i := lo; i < hi; i++ {
            b := p.hooks[i]
            if b != nil && b.count > 1 {
                if key := f(p.items[i], b.rep); key != 0 {
                    marks[i] = key
                    anyNonZero.Store(true)
                }
            }
        }
    })

    if !anyNonZero.Load() {
        return false
    }

    p.buckets = p.buckets[:0]
    for idx, key := range marks {
        if key == 0 {
            continue
        }
        b := p.hooks[idx]
        if b == nil || b.count <= 1 {
            continue
        }
        v := p.items[idx]
        target := p.lookupBucket(b, key, step)
        if target == nil {
            target = p.newBlock(1, v, step)
            p.buckets = append(p.buckets, splitBucket[T]{
                origin: b,
                key:    key,
                step:   step,
                blk:    target,
            })
            p.blocks++
        } else {
            target.count++
        }
        p.hooks[idx] = target
        b.count--
        if b.count == 0 {
            p.recycleBlock(b)
        }
    }

    return true
}

func parallelFor(n, workers int, body func(lo, hi int)) {
    if workers <= 0 {
        workers = runtime.GOMAXPROCS(0)
    }
    if workers == 1 || n < 2*workers {
        body(0, n)
        return
    }
    chunk := max(1, n/(workers*8))
    var next atomic.Int64
    var wg sync.WaitGroup
    wg.Add(workers)
    for w := 0; w < workers; w++ {
        go func() {
            defer wg.Done()
            for {
                lo := int(next.Add(int64(chunk))) - chunk
                if lo >= n {
                    return
                }
                body(lo, min(lo+chunk, n))
            }
        }()
    }
    wg.Wait()
}
