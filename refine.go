package partition

import (
    "runtime"
    "sync"
    "sync/atomic"
)


// Generic partition refinement for elements of type T.
type Refinement[T comparable] struct {
    // The number of refinement steps carried out so far.
    steps int
    // Slice of blocks indexed by internal element index.
    hooks []*block[T]
    // Function mapping element T to its internal index (-1 if untracked).
    index func(T) int
    // Slice of elements corresponding to internal indices.
    items []T
    // Blocks for recycling.
    pool []*block[T]
}

type block[T comparable] struct {
    // The number of elements in the block.
    count int
    // Pointer to the split block during a refinement.
    split *block[T]
    // The first block element.
    first T
    // Is the pointer split and first valid, i.e., was the block split created
    // in the current refinement step (valid == p.step)?
    valid int
}

// Refine first refines the partition on the given elements, starting with the
// trivial partition (a single block) and iteratively refining the blocks
// according to the "splitters" in splits. Afterwards, Refine calls head for the
// first element in each final block and tail is called for the other elements
// in each block, where tail's second argument is the block's first element.
func Refine[T comparable](head func(T), tail func(T, T), elems []T, splits ...[]T) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for _, s := range splits {
            p.Refine(s)
        }
        p.Apply(head, tail)
    }
}

// RefineFunc is similar to Refine, except that its last function argument
// replaces Refine's last variadic arguments splits.  The function splits in the
// ith iteration a block into the two blocks: one for the elements for which the
// function returns true and the other for the elements for which the function
// returns false.  Note that one of the new blocks could be empty.  The
// partition is refined until the parition is stable, i.e., the function returns
// false for all elements in all blocks.
func RefineFunc[T comparable](head func(T), tail func(T, T), elems []T, split func(int, T) bool) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for {
            change := false
            p.RefineFunc(func(elem T) bool { s := split(p.steps, elem); change = change || s; return s })
            if !change {
                // The partition has not changed. Terminate.
                break
            }
        }
        p.Apply(head, tail)
    }
}

// Old RefineFunc:
// refineFunc is similar to Refine, except that its argument splitFuncs replaces
// refine's last argument splits. For each provided split function, RefineFunc
// carries out a refinement steps.
func refineFunc[T comparable](head func(T), tail func(T, T), elems []T, splits ...func(T) bool) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for _, s := range splits {
            p.RefineFunc(s)
        }
        p.Apply(head, tail)
    }
}

// NewRefinement returns the partition with a single block that contains all
// elements.
func NewRefinement[T comparable](elems ...T) *Refinement[T] {
    m := make(map[T]int, len(elems))
    p := &Refinement[T]{
        hooks: make([]*block[T], len(elems)),
        index: func(v T) int {
            if idx, ok := m[v]; ok {
                return idx
            }
            return -1
        },
        items: make([]T, len(elems)),
    }
    // Populate map and slices.
    for i, v := range elems {
        m[v] = i
        p.items[i] = v
    }
    if len(elems) > 0 {
        b := p.newBlock(len(elems))
        for i := range p.hooks {
            p.hooks[i] = b
        }
    }
    return p
}

// NewRefinementInt returns a partition optimized for contiguous integer
// elements 0 through n-1. Operations on this structure bypass map lookups for
// maximum performance.
func NewRefinementInt(n int) *Refinement[int] {
    p := &Refinement[int]{
        hooks: make([]*block[int], n),
        index: func(v int) int {
            if v >= 0 && v < n {
                return v
            }
            return -1
        },
        items: make([]int, n),
    }
    // Populate slices.
    for i := 0; i < n; i++ {
        p.items[i] = i
    }
    if n > 0 {
        b := p.newBlock(n)
        for i := 0; i < n; i++ {
            p.hooks[i] = b
        }
    }
    return p
}

// Len returns the number of elements for which the partition is refined.
func (p *Refinement[T]) Len() int {
    return len(p.items)
}

// Count returns the number of blocks.
func (p *Refinement[T]) Count() int {
    c := 0
    p.Apply(func(_ T) { c++ }, nil)
    return c
}

// Size returns the size of the block that contains v.  If v is not tracked,
// Size returns 0.
func (p *Refinement[T]) Size(v T) int {
    idx := p.index(v)
    if idx < 0 {
        return 0
    }
    b := p.hooks[idx]
    if b == nil {
        return 1
    }
    return b.count
}

// Reset resets all elements to a single partition without clearing tracked
// element identities.
func (p *Refinement[T]) Reset() {
    if len(p.items) > 0 {
        b := p.newBlock(len(p.items))
        for i, c := range p.hooks {
            if c != nil {
                c.count--
                if c.count == 0 {
                    p.recycleBlock(c)
                }
            }
            p.hooks[i] = b
        }
    }
    p.steps = 0
}

// Next prepares for the next refinement step.  In particular, the split pointer
// in each block becomes invalid.
func (p *Refinement[T]) next() {
    p.steps++
}

// Refine splits each block in the partition according to the subset s.
func (p *Refinement[T]) Refine(s []T) {
    p.next()
    for _, v := range s {
        if idx := p.index(v); idx >= 0 {
            if b := p.hooks[idx]; b != nil {
                p.splitByElem(v, idx, b)
            }
        }
    }
}

// splitByElem removes the element v from its block b, provided that the block
// is not a singleton.  Note that it is assumed that v is an element of b.
func (p *Refinement[T]) splitByElem(v T, idx int, b *block[T]) {
    if b.valid == p.steps {
        // The block b was already split in this refinement step. Put v into the
        // previously newly created block.
        b.split.count++
        p.hooks[idx] = b.split
        if b.count == 1 {
            // v was the last element in the block b. Since b is empty now, we
            // can recycle it.
            p.recycleBlock(b)
        } else {
            // The block b still contains at least one other element.
            b.count--
            // Note that if b.count == 1 now, we cannot recycle b here, since we
            // do not know the other element w in b and set p.hooks[w] = nil.
        }
    } else if b.count == 1 {
        // Block b is a singleton and can be recycled.
        p.hooks[idx] = nil
        p.recycleBlock(b)
    } else {
        // Split block and put v in a new block.  Also memorize the new block
        // and that the block was changed in this refinement step.
        b.valid = p.steps
        b.split = p.newBlock(1)
        p.hooks[idx] = b.split
        b.count--
    }
}

// RefineFunc is the dual version of Refine, using a predicate.
func (p *Refinement[T]) RefineFunc(f func(T) bool) {
    p.next()
    for idx, b := range p.hooks {
        if b != nil {
            p.splitByFunc(p.items[idx], idx, b, f)
        }
    }
}

// splitByFunc removes the element v from its block b, provided f(v) is true and
// that the block is not a singleton.  Note that it is assumed that v is an
// element of b.
func (p *Refinement[T]) splitByFunc(v T, idx int, b *block[T], f func(T) bool) {
    if b.valid != p.steps {
        // The block b has not yet been changed in this refinement step.
        if b.count == 1 {
            // The block b is a singleton.  No need to split b (even if f(v) is
            // true).  But b can be recycled.
            p.hooks[idx] = nil
            p.recycleBlock(b)
        } else if f(v) {
            // Split block and put v in a new block.  Also memorize the new
            // block.  Note that b contains at least one other element w.  If w
            // is the only element in b, b cannot be recycled, since we do not
            // know w and can set p.hooks[w] = nil.
            b.valid = p.steps
            b.split = p.newBlock(1)
            p.hooks[idx] = b.split
            b.count--
        }
    } else if f(v) {
        // b has been split previously in this refinement step.  Move v to
        // the previously newly created block.
        b.split.count++
        p.hooks[idx] = b.split
        if b.count == 1 {
            // b is empty now.
            p.recycleBlock(b)
        } else {
            b.count--
            // Even if b contains now a single element w, b cannot be
            // recycled, since we do not know w and can set p.hooks[w] =
            // nil.
        }
    }
}

// Apply applies head to the first visited element in a block and tail to the
// other elements in the block, where tail's first argument is the block's first
// visited element and the second argument the later visited block elements.
// Note that there is no guarantee on the order in which the elements in a block
// are visited.
func (p *Refinement[T]) Apply(head func(T), tail func(T, T)) {
    p.next()
    for idx, b := range p.hooks {
        v := p.items[idx]
        switch {
        case b == nil || b.count == 1: // Singleton block.
            head(v)
        case b.valid < p.steps: // Nonsingleton block that we have not seen before.
            head(v)
            // Memorize that the block's first element was visited.
            b.valid = p.steps
            // Memorize the block's first element.
            b.first = v
        case tail != nil: // Nonsingleton block that we have seen before.
            tail(b.first, v)
        }
    }
}

// Equivalent returns true if x and y are in the same block.  Equivalent returns
// false, otherwise.  If x and y are not tracked, Equivalent returns also false.
func (p *Refinement[T]) Equivalent(x, y T) bool {
    ix := p.index(x)
    if ix < 0 {
        // Element x not tracked.
        return false
    }
    iy := p.index(y)
    if iy < 0 {
        // Element y not tracked.
        return false
    }
    if x == y {
        return true
    }

    // Note that if x (or y) the block could be nil
    hx := p.hooks[ix]
    hy := p.hooks[iy]
    return hx != nil && hy != nil && hx == hy
}

// Elems returns the elements over which the partition is defined, i.e., the
// union of all blocks.
func (p *Refinement[T]) Elems() []T {
    return p.items
}

// RootElems returns a slice that contains for each block one element, i.e.,
// block's root.  There is no guarantee on the order of the elements in the
// returned slice.
func (p *Refinement[T]) RootElems() []T {
    r := make([]T, 0, p.Count())
    p.Apply(func(e T) { r = append(r, e) }, nil)
    return r
}

// Block returns the elements of the block that contains x.  If x is not
// tracked, Block returns nil.
func (p *Refinement[T]) BlockElems(x T) []T {
    idx := p.index(x)
    if idx < 0 {
        return nil
    }
    b := p.hooks[idx]
    if b == nil || b.count == 1 {
        return []T{x}
    }

    r := make([]T, 0, b.count)
    for i, c := range p.hooks {
        if c == b {
            r = append(r, p.items[i])
            if len(r) == b.count {
                // We can stop early.
                break
            }
        }
    }
    return r
}

// Helper functions for blocks: creation and recycling.

func (p *Refinement[T]) newBlock(n int) *block[T] {
    if len(p.pool) == 0 {
        // Create a fresh block, since noone can be recycled.
        return &block[T]{count: n}
    }

    // Recycle block from the pool.
    b := p.pool[len(p.pool)-1]
    p.pool = p.pool[:len(p.pool)-1]
    // Initialize recycled block (b.first will be set by Apply).
    b.count, b.split, b.valid = n, nil, 0
    return b
}

func (p *Refinement[T]) recycleBlock(b *block[T]) {
    p.pool = append(p.pool, b)
}

// Iterators

// Roots returns an iterator over the root elements of the blocks.  There is no
// guarantee on the order of the elements.
func (p *Refinement[T]) Roots() func(yield func(T) bool) {
    p.next()
    return func(yield func(T) bool) {
        for idx, b := range p.hooks {
            v := p.items[idx]
            switch {
            case b == nil || b.count == 1: // Singleton block.
                if !yield(v) {
                    return
                }
            case b.valid < p.steps: // Nonsingleton block that we have not seen before.
                if !yield(v) {
                    return
                }
                b.valid = p.steps
                b.first = v
            }
        }
    }
}

// Block returns an iterator over all elements in the block containing x.  There
// is no guarantee on the order of the elements.  If x is not tracked, the
// iterator yields nothing.
func (p *Refinement[T]) Block(x T) func(yield func(T) bool) {
    return func(yield func(T) bool) {
        idx := p.index(x)
        if idx < 0 {
            return
        }
        b := p.hooks[idx]
        if b == nil || b.count == 1 {
            if !yield(x) {
                return
            }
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


/////////

// RefineFuncPar is like RefineFunc, but evaluates split concurrently.
// split must be safe for concurrent use and may only READ the partition
// (Equivalent, Size, Block, ...). It must not call Refine*, Apply, or Roots,
// which mutate internal state.
func RefineFuncPar[T comparable](head func(T), tail func(T, T), elems []T, split func(int, T) bool, workers int) {
    if len(elems) == 0 {
        return
    }
    p := NewRefinement(elems...)
    for p.RefineFuncPar(split, workers) { }
    p.Apply(head, tail)
}

// RefineFuncPar performs one refinement step and reports whether any element
// was selected by f. During the step, f observes the partition as it was at
// the beginning of the step (snapshot semantics).
func (p *Refinement[T]) RefineFuncPar(f func(int, T) bool, workers int) bool {
    p.next()
    step := p.steps
    marks := make([]bool, len(p.items)) // could be a reusable scratch field

    // Phase 1: parallel, read-only on the partition, disjoint writes to marks.
    parallelFor(len(p.items), workers, func(lo, hi int) {
        for i := lo; i < hi; i++ {
            // Like the sequential code: no predicate calls for singletons.
            if b := p.hooks[i]; b != nil && b.count > 1 {
                marks[i] = f(step, p.items[i])
            }
        }
    })

    changed := false
    for _, m := range marks {
        if m {
            changed = true
            break
        }
    }
    if !changed {
        return false
    }

    // Phase 2: sequential structural update, reusing the tested split logic.
    cur := 0
    byMark := func(T) bool { return marks[cur] }
    for idx, b := range p.hooks {
        if b != nil {
            cur = idx
            p.splitByFunc(p.items[idx], idx, b, byMark)
        }
    }
    return true
}

// parallelFor runs body over [0,n) in dynamically scheduled chunks, which
// balances load when predicate costs vary per element.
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
