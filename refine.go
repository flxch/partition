package partition

import (
    "runtime"
    "sync"
    "sync/atomic"
)

// Sequential partition refinement.
//
// A Refinement is a partition of a fixed set of elements. It starts with one
// block that contains all elements and is refined step by step. Every step
// groups the elements of each block by a key, and a block is split into one
// block per distinct key. A block whose elements all have the same key is not
// split. Blocks are never merged.
//
// The ways to compute the key are:
//
//   - Refine: the key is "is the element in the splitter s?".
//   - RefinePred: the key is the boolean f(elem, rep).
//   - RefineMulti: the key is the integer f(elem, rep).
//   - RefineKey: the key is key(elem), of any comparable type.
//
// where rep is the representative of the element's block: the member of the
// block that comes first in the order in which the elements were given to
// NewRefinement. The representative is chosen anew for every step, so it is
// always a member of the block, no matter how the block came into being.
//
// Snapshot semantics. All keys of a step are computed first, against the
// partition as it was when the step began; only then is the partition
// modified. While the callbacks of a step run, the partition therefore does
// not change, and queries such as Equivalent, Class and Size see the partition
// at the beginning of the step for every element of the block. This is what
// makes it possible to compare an element with the representative of its block
// in terms of the partition itself, e.g., to minimize a DFA: two states are
// separated if they have different acceptance or if their successors under
// some letter are not Equivalent. (If the partition changed while the elements
// of one block were evaluated, elements of one block would be judged against
// different partitions and equivalent states could be separated.)
//
// A callback may call the read-only methods Equivalent, Class, Size, Len,
// Count, Steps, Elems, Block and BlockElems. It must not call a method that
// modifies the partition or the bookkeeping (Refine*, Reset, Apply, Roots).


// Refinement represents a partition over a set of elements of type T. It is
// not safe for concurrent use, except that the callbacks of the Par variants
// run concurrently and may use the read-only methods.
type Refinement[T comparable] struct {
    // Number of refinement steps performed so far.
    steps   int
    // Number of blocks.
    blocks  int
    // Source of block ids.
    nextID  int
    // True when elements are the integers 0..len(items)-1 (T is int).
    dense   bool
    // Block of each element, indexed by internal element index. Never nil.
    hooks   []*block[T]
    // Index lookup for non-dense element types.
    index   func(T) int
    // Elements, indexed by internal element index.
    items   []T
    // Blocks released by Reset, for reuse.
    pool   []*block[T]
    // Per element: last step in which it was listed in a splitter of Refine.
    stamp  []int
    // Scratch for Refine: the distinct tracked elements of the splitter.
    idxBuf []int
    // Reusable []K with the keys of a step (K varies, hence any).
    keys   any
    // Reusable map from (block, key) to the new block (K varies, hence any).
    groups any
}

type block[T comparable] struct {
    // Number of elements in the block.
    count  int
    // Unique id of the block (see Class).
    id     int
    // Last step in which the block was prepared (see prepare, Refine).
    tag    int
    // Valid if tag is the current step: lowest element index in the block.
    repIdx int
    // Valid if tag is the current step: the keys of the block are not all equal.
    mixed  bool
    // Refine: number of splitter elements in the block, and its size at the
    // beginning of the step.
    marked int
    total  int
    // Refine: the block that receives the splitter elements of this block.
    split  *block[T]
    // First visited element recorded by Apply or Roots.
    first  T
    // Step in which first was recorded.
    valid  int
}

// NewRefinement returns a partition with a single block containing all elems.
// The elements must be pairwise distinct; NewRefinement panics otherwise.
func NewRefinement[T comparable](elems ...T) *Refinement[T] {
    n := len(elems)
    p := &Refinement[T]{}
    if n == 0 {
        p.index = func(T) int { return -1 }
        return p
    }
    m := make(map[T]int, n)
    p.hooks = make([]*block[T], n)
    p.items = make([]T, n)
    for i, v := range elems {
        m[v] = i
        p.items[i] = v
    }
    if len(m) != n {
        panic("partition: NewRefinement requires pairwise distinct elements")
    }
    p.index = func(v T) int {
        if idx, ok := m[v]; ok {
            return idx
        }
        return -1
    }
    p.initRoot()
    return p
}

// NewRefinementInt returns a partition optimized for contiguous integer
// elements 0 through n-1, bypassing map lookups. Other integers are untracked.
func NewRefinementInt(n int) *Refinement[int] {
    p := &Refinement[int]{dense: true}
    if n <= 0 {
        p.index = func(int) int { return -1 }
        return p
    }
    p.hooks = make([]*block[int], n)
    p.items = make([]int, n)
    for i := range p.items {
        p.items[i] = i
    }
    p.index = func(v int) int {
        if v >= 0 && v < n {
            return v
        }
        return -1
    }
    p.initRoot()
    return p
}

// initRoot puts all elements into one block.
func (p *Refinement[T]) initRoot() {
    b := p.newBlock(len(p.items))
    for i := range p.hooks {
        p.hooks[i] = b
    }
    p.blocks = 1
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
func (p *Refinement[T]) Len() int { return len(p.items) }

// Count returns the current number of blocks in the partition.
func (p *Refinement[T]) Count() int { return p.blocks }

// Steps returns the number of steps performed so far (every refinement step,
// Apply and Roots count as a step).
func (p *Refinement[T]) Steps() int { return p.steps }

// Size returns the size of the block containing v, or 0 if v is not tracked.
func (p *Refinement[T]) Size(v T) int {
    idx := p.indexOf(v)
    if idx < 0 {
        return 0
    }
    return p.hooks[idx].count
}

// Class returns the id of the block containing v, or -1 if v is not tracked.
// Two elements are in the same block iff they have the same Class. Ids are
// never reused, but a block that is split keeps its id for the group of its
// representative, so an id identifies a block only at one point in time. In a
// callback of a refinement step the partition does not change, so Class can be
// used there to build keys (e.g., the classes of the successors of a state).
func (p *Refinement[T]) Class(v T) int {
    idx := p.indexOf(v)
    if idx < 0 {
        return -1
    }
    return p.hooks[idx].id
}

// Reset collapses all tracked elements back into a single block and resets
// the step counter.
func (p *Refinement[T]) Reset() {
    p.steps = 0
    clear(p.stamp)
    if len(p.items) == 0 {
        p.blocks = 0
        return
    }
    // Every element gives up its share of its block; a block is released when
    // its last element has done so.
    for _, b := range p.hooks {
        b.count--
        if b.count == 0 {
            p.recycleBlock(b)
        }
    }
    p.initRoot()
}

func (p *Refinement[T]) next() { p.steps++ }

// newBlock returns an empty block with room for count elements.
func (p *Refinement[T]) newBlock(count int) *block[T] {
    p.nextID++
    if len(p.pool) == 0 {
        return &block[T]{count: count, id: p.nextID}
    }
    b := p.pool[len(p.pool)-1]
    p.pool = p.pool[:len(p.pool)-1]
    *b = block[T]{count: count, id: p.nextID}
    return b
}

func (p *Refinement[T]) recycleBlock(b *block[T]) {
    *b = block[T]{} // do not keep elements or other blocks alive
    p.pool = append(p.pool, b)
}

// ---------------------------------------------------------------------------
// Refinement by a splitter
// ---------------------------------------------------------------------------

// Refine splits every block B for which s contains some but not all elements
// into B ∩ s and B \ s. Elements that are not tracked are ignored and
// duplicates in s are harmless. It returns true if a block was split. It takes
// time proportional to len(s).
func (p *Refinement[T]) Refine(s []T) bool {
    p.next()
    step := p.steps
    if p.stamp == nil {
        p.stamp = make([]int, len(p.items))
    }

    // Pass 1: count the splitter elements per block.
    idxs := p.idxBuf[:0]
    for _, v := range s {
        idx := p.indexOf(v)
        if idx < 0 || p.stamp[idx] == step {
            continue
        }
        p.stamp[idx] = step
        idxs = append(idxs, idx)
        b := p.hooks[idx]
        if b.tag != step {
            b.tag, b.marked, b.total, b.split = step, 0, b.count, nil
        }
        b.marked++
    }

    // Pass 2: move the splitter elements of the blocks that are not contained
    // in the splitter completely.
    changed := false
    for _, idx := range idxs {
        b := p.hooks[idx] // idx has not been moved yet: its original block
        if b.marked == b.total {
            continue
        }
        if b.split == nil {
            b.split = p.newBlock(0)
            p.blocks++
        }
        b.split.count++
        b.count--
        p.hooks[idx] = b.split
        changed = true
    }
    p.idxBuf = idxs[:0]
    return changed
}

// ---------------------------------------------------------------------------
// Refinement by keys
// ---------------------------------------------------------------------------

// prepare starts a step: it chooses the representative of every block that has
// more than one element (the member with the lowest index).
func (p *Refinement[T]) prepare() int {
    p.next()
    step := p.steps
    for idx, b := range p.hooks {
        if b.count > 1 && b.tag != step {
            b.tag, b.repIdx, b.mixed = step, idx, false
        }
    }
    return step
}

// keysFor returns a slice with room for the keys of all elements.
func keysFor[T, K comparable](p *Refinement[T]) []K {
    n := len(p.items)
    if s, ok := p.keys.([]K); ok && cap(s) >= n {
        return s[:n]
    }
    s := make([]K, n)
    p.keys = s
    return s
}

// evalKeys computes the key of every element of every block with more than one
// element, using up to workers goroutines. The partition is not modified.
func evalKeys[T, K comparable](p *Refinement[T], keys []K, workers int, f func(elem, rep T) K) {
    parallelFor(len(p.items), workers, func(lo, hi int) {
        for i := lo; i < hi; i++ {
            if b := p.hooks[i]; b.count > 1 {
                keys[i] = f(p.items[i], p.items[b.repIdx])
            }
        }
    })
}

// groupKey identifies the group of the elements of a block with a given key.
type groupKey[T, K comparable] struct {
    b *block[T]
    k K
}

// splitByKeys modifies the partition: every block whose elements do not all
// have the same key is split into one block per key. The group of the
// representative keeps the block (so a block never becomes empty), every other
// group becomes a new block. It returns true if a block was split.
func splitByKeys[T, K comparable](p *Refinement[T], step int, keys []K) bool {
    mixed := false
    for i, b := range p.hooks {
        if b.count > 1 && !b.mixed && keys[i] != keys[b.repIdx] {
            b.mixed = true
            mixed = true
        }
    }
    if !mixed {
        return false
    }

    groups, _ := p.groups.(map[groupKey[T, K]]*block[T])
    if groups == nil {
        groups = make(map[groupKey[T, K]]*block[T])
        p.groups = groups
    } else {
        clear(groups)
    }
    for i, b := range p.hooks { // b is the original block of element i
        if b.tag != step || !b.mixed {
            continue // singleton, new in this step, or not mixed
        }
        k := keys[i]
        if k == keys[b.repIdx] {
            continue // stays with the representative
        }
        g := groupKey[T, K]{b, k}
        t := groups[g]
        if t == nil {
            t = p.newBlock(0)
            groups[g] = t
            p.blocks++
        }
        t.count++
        b.count--
        p.hooks[i] = t
    }
    clear(groups) // do not keep blocks alive
    return true
}

// RefinePred performs one refinement step: the elements of a block are grouped
// by f(elem, rep). If f is false for the representative, the block splits into
// the elements for which f is true and the others. A block for which f has the
// same value for all elements is not split. f may use the partition (see the
// package comment for the snapshot semantics). RefinePred returns true if a
// block was split.
func (p *Refinement[T]) RefinePred(f func(elem, rep T) bool) bool {
    return p.RefinePredPar(f, 1)
}

// RefinePredPar is RefinePred with f evaluated by up to workers goroutines
// (workers <= 0 means GOMAXPROCS). f must be safe for concurrent use and may
// only read the partition.
func (p *Refinement[T]) RefinePredPar(f func(elem, rep T) bool, workers int) bool {
    step := p.prepare()
    keys := keysFor[T, bool](p)
    evalKeys(p, keys, workers, f)
    return splitByKeys(p, step, keys)
}

// RefineMulti performs one refinement step: the elements of a block are grouped
// by f(elem, rep). Conventionally f returns 0 for elements that behave like the
// representative. A block for which f has the same value for all elements is
// not split. See RefinePred for the other properties.
func (p *Refinement[T]) RefineMulti(f func(elem, rep T) int) bool {
    return p.RefineMultiPar(f, 1)
}

// RefineMultiPar is RefineMulti with f evaluated by up to workers goroutines.
func (p *Refinement[T]) RefineMultiPar(f func(elem, rep T) int, workers int) bool {
    step := p.prepare()
    keys := keysFor[T, int](p)
    evalKeys(p, keys, workers, f)
    return splitByKeys(p, step, keys)
}

// RefineKey performs one refinement step: the elements of a block are grouped
// by key(elem). The key can be any comparable value, e.g., the signature of a
// state (its acceptance and the classes of its successors). The partition is
// refined by one step of Moore's algorithm. See RefinePred for the other
// properties.
func (p *Refinement[T]) RefineKey[K comparable](key func(elem T) K) bool {
    return p.RefineKeyPar(key, 1)
}

// RefineKeyPar is RefineKey with key evaluated by up to workers goroutines.
func (p *Refinement[T]) RefineKeyPar[K comparable](key func(elem T) K, workers int) bool {
    step := p.prepare()
    keys := keysFor[T, K](p)
    evalKeys(p, keys, workers, func(elem, _ T) K { return key(elem) })
    return splitByKeys(p, step, keys)
}

// ---------------------------------------------------------------------------
// Functions that refine until the partition is stable
// ---------------------------------------------------------------------------

// Refine refines the trivial partition over elems by the splitters, one after
// the other. Afterwards, Refine calls head for the first element of each block
// and tail(first, other) for the remaining elements of the block.
func Refine[T comparable](head func(T), tail func(T, T), elems []T, splits ...[]T) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for _, s := range splits {
            p.Refine(s)
        }
        p.Apply(head, tail)
    }
}

// RefinePred refines the trivial partition over elems with RefinePred steps
// until the partition is stable (a step splits no block), and then calls head
// and tail as Refine does. pred receives the partition p so that it can compare
// an element with its representative in terms of the partition, e.g., with
// p.Equivalent. In a call of pred the partition does not change (see the
// package comment). pred must eventually become false/uniform for all blocks.
func RefinePred[T comparable](head func(T), tail func(T, T), elems []T, pred func(p *Refinement[T], elem, rep T) bool) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for p.RefinePred(func(elem, rep T) bool { return pred(p, elem, rep) }) { }
        p.Apply(head, tail)
    }
}

// RefinePredPar is RefinePred with pred evaluated by up to workers goroutines.
// pred must be safe for concurrent use and may only read the partition.
func RefinePredPar[T comparable](head func(T), tail func(T, T), elems []T, pred func(p *Refinement[T], elem, rep T) bool, workers int) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for p.RefinePredPar(func(elem, rep T) bool { return pred(p, elem, rep) }, workers) { }
        p.Apply(head, tail)
    }
}

// RefineMulti is like RefinePred, but with RefineMulti steps.
func RefineMulti[T comparable](head func(T), tail func(T, T), elems []T, classify func(p *Refinement[T], elem, rep T) int) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for p.RefineMulti(func(elem, rep T) int { return classify(p, elem, rep) }) { }
        p.Apply(head, tail)
    }
}

// RefineMultiPar is RefineMulti with classify evaluated by up to workers
// goroutines.
func RefineMultiPar[T comparable](head func(T), tail func(T, T), elems []T, classify func(p *Refinement[T], elem, rep T) int, workers int) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for p.RefineMultiPar(func(elem, rep T) int { return classify(p, elem, rep) }, workers) { }
        p.Apply(head, tail)
    }
}

// RefineKey is like RefinePred, but with RefineKey steps (Moore's algorithm).
func RefineKey[T, K comparable](head func(T), tail func(T, T), elems []T, key func(p *Refinement[T], elem T) K) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for p.RefineKey(func(elem T) K { return key(p, elem) }) { }
        p.Apply(head, tail)
    }
}

// RefineKeyPar is RefineKey with key evaluated by up to workers goroutines.
func RefineKeyPar[T, K comparable](head func(T), tail func(T, T), elems []T, key func(p *Refinement[T], elem T) K, workers int) {
    if len(elems) > 0 {
        p := NewRefinement(elems...)
        for p.RefineKeyPar(func(elem T) K { return key(p, elem) }, workers) { }
        p.Apply(head, tail)
    }
}

// ---------------------------------------------------------------------------
// Queries
// ---------------------------------------------------------------------------

// Apply invokes head for one element in each block and tail(first, elem) for
// the remaining elements in multi-element blocks. It counts as a step.
func (p *Refinement[T]) Apply(head func(T), tail func(T, T)) {
    p.next()
    for idx, b := range p.hooks {
        v := p.items[idx]
        switch {
        case b.count <= 1:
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
    return p.hooks[ix] == p.hooks[iy]
}

// Elems returns the underlying slice of tracked elements.
func (p *Refinement[T]) Elems() []T { return p.items }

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
    if b.count <= 1 {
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

// Roots returns an iterator yielding one element per block. It counts as a
// step.
func (p *Refinement[T]) Roots() func(yield func(T) bool) {
    p.next()
    return func(yield func(T) bool) {
        for idx, b := range p.hooks {
            v := p.items[idx]
            switch {
            case b.count <= 1:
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
        if b.count <= 1 {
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

// parallelFor runs body over [0,n) in dynamically scheduled chunks, which
// balances the load when the cost of the elements varies.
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
