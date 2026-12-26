package partition

import "iter"

// Refinement is a partition of a fixed set of elements. It starts with one block
// that contains all elements, and is refined step by step (see Refine,
// RefinePred and RefineKey). Blocks are never merged. A Refinement is not safe
// for concurrent use, except that all methods that only query the partition may
// be called concurrently with each other.
//
// # Representation
//
// The elements are numbered 0, ..., n-1 in the order in which they were given
// to NewRefinement. A permutation elems of the numbers is kept such that every
// block occupies a contiguous range of it. pos is the inverse permutation, and
// block[i] is the id of the block of element i. A block is described by the
// first position of its range and its size. Splitting a block means moving
// elements within the range and registering the new range as a block.
//
// This is the classical "refinable partition". It needs no object per block, a
// block with a single element costs one table entry, the members of a block are
// next to each other in memory, and the members of a block can be enumerated
// without looking at all elements.
type Refinement[T comparable] struct {
	// The elements, in input order, and the map from an element to its index. If
	// dense is set, the elements are the integers 0, ..., n-1, and index is not
	// used (see indexOf).
	items []T
	index func(T) int
	dense bool

	// The partition: see above.
	elems  []int
	pos    []int
	block  []int
	blocks []blockInfo

	// Blocks that may have more than one element. Every block with at least two
	// elements is in the list. Blocks with one element are removed from it when
	// a step starts, so a step only looks at the elements that can still move.
	active []int

	// Number of refinement steps so far, and number of goroutines that evaluate
	// keys in a step (see SetWorkers).
	steps   int
	workers int

	// Memory that steps reuse.
	sc stepScratch
}

// blockInfo describes a block. The ids of blocks are the indices into
// Refinement.blocks. They are assigned in the order of creation, and they are
// dense: the ids of all blocks are 0, ..., Count()-1.
type blockInfo struct {
	start  int // position of the first element of the block in elems
	size   int // number of elements
	marked int // Refine: number of splitter elements moved to the front of the range
}

// NewRefinement returns a partition with a single block containing all elems.
// The elements must be pairwise distinct; NewRefinement panics otherwise. The
// partition keeps its own copy of elems, so the caller may modify the slice
// afterwards.
func NewRefinement[T comparable](elems []T) *Refinement[T] {
	n := len(elems)
	p := &Refinement[T]{items: make([]T, n), workers: 1}
	m := make(map[T]int, n)
	for i, v := range elems {
		m[v] = i
		p.items[i] = v
	}
	if len(m) != n {
		panic("partition: NewRefinement requires pairwise distinct elements")
	}
	p.index = func(v T) int {
		if i, ok := m[v]; ok {
			return i
		}
		return -1
	}
	p.Reset()
	return p
}

// NewRefinementInt returns a partition with a single block containing the
// integers 0, ..., n-1 (none if n <= 0). Other integers are not tracked. It is
// faster than NewRefinement because the element is its own index, so no map
// from elements to indices is needed.
func NewRefinementInt(n int) *Refinement[int] {
	n = max(n, 0)
	p := &Refinement[int]{items: make([]int, n), dense: true, workers: 1}
	for i := range p.items {
		p.items[i] = i
	}
	p.Reset()
	return p
}

// Reset collapses all elements into a single block again and resets the step
// counter. It keeps the memory of the partition for reuse.
func (p *Refinement[T]) Reset() {
	n := len(p.items)
	p.steps = 0
	p.elems = resized(p.elems, n)
	p.pos = resized(p.pos, n)
	p.block = resized(p.block, n)
	for i := 0; i < n; i++ {
		p.elems[i], p.pos[i], p.block[i] = i, i, 0
	}
	p.blocks = p.blocks[:0]
	p.active = p.active[:0]
	if n > 0 {
		p.newBlock(0, n)
		if n > 1 {
			p.active = appendDoubling(p.active, 0)
		}
	}
}

// resized returns a slice of length n, reusing s if it is large enough. The
// contents are unspecified.
func resized(s []int, n int) []int {
	if cap(s) < n {
		return make([]int, n)
	}
	return s[:n]
}

// SetWorkers sets the number of goroutines that evaluate the callbacks of
// RefinePred and RefineKey: 1 (the default) evaluates them in the calling
// goroutine, n > 1 uses n goroutines, and n <= 0 uses GOMAXPROCS goroutines.
// With more than one goroutine, the callbacks must be safe for concurrent use;
// they may call all methods that only query the partition.
func (p *Refinement[T]) SetWorkers(n int) { p.workers = n }

// newBlock registers a block with the given range of elems and returns its id.
func (p *Refinement[T]) newBlock(start, size int) int {
	p.blocks = appendDoubling(p.blocks, blockInfo{start: start, size: size})
	return len(p.blocks) - 1
}

// appendDoubling is append with a growth factor of 2. The built-in append grows
// large slices by only 25%, which allocates about five times the final size in
// total when a slice is built one element at a time, as the table of blocks is.
func appendDoubling[E any](s []E, v E) []E {
	if len(s) == cap(s) {
		grown := make([]E, len(s), max(16, 2*len(s)))
		copy(grown, s)
		s = grown
	}
	return append(s, v)
}

// swap exchanges the elements at the positions a and b of elems.
func (p *Refinement[T]) swap(a, b int) {
	ea, eb := p.elems[a], p.elems[b]
	p.elems[a], p.elems[b] = eb, ea
	p.pos[ea], p.pos[eb] = b, a
}

// indexOf returns the index of v, or -1 if v is not tracked.
func (p *Refinement[T]) indexOf(v T) int {
	if p.dense {
		i := any(v).(int)
		if i >= 0 && i < len(p.items) {
			return i
		}
		return -1
	}
	return p.index(v)
}

// ---------------------------------------------------------------------------
// Queries. None of them modifies the partition.
// ---------------------------------------------------------------------------

// Len returns the number of elements.
func (p *Refinement[T]) Len() int { return len(p.items) }

// Count returns the number of blocks.
func (p *Refinement[T]) Count() int { return len(p.blocks) }

// Steps returns the number of refinement steps (calls of Refine, RefinePred
// and RefineKey) since the partition was created or reset.
func (p *Refinement[T]) Steps() int { return p.steps }

// Elems returns the elements in input order. The slice must not be modified.
func (p *Refinement[T]) Elems() []T { return p.items }

// Equivalent reports whether x and y are tracked and in the same block.
func (p *Refinement[T]) Equivalent(x, y T) bool {
	ix, iy := p.indexOf(x), p.indexOf(y)
	return ix >= 0 && iy >= 0 && p.block[ix] == p.block[iy]
}

// Size returns the size of the block of v, or 0 if v is not tracked.
func (p *Refinement[T]) Size(v T) int {
	if i := p.indexOf(v); i >= 0 {
		return p.blocks[p.block[i]].size
	}
	return 0
}

// Class returns the id of the block of v, or -1 if v is not tracked. Two
// elements are in the same block iff they have the same Class. The ids of the
// blocks are 0, ..., Count()-1, so they can be used as indices. A block keeps
// its id as long as it exists: when a block is split, one of the parts keeps the
// id and the other parts get new ids (Count() grows by one for each of them).
// Reset starts again with the id 0.
//
// While a step is evaluated the partition does not change, so Class can be used
// in the callbacks of RefinePred and RefineKey, for instance to build the
// signature of a state from the classes of its successors.
func (p *Refinement[T]) Class(v T) int {
	if i := p.indexOf(v); i >= 0 {
		return p.block[i]
	}
	return -1
}

// Rep returns the representative of the block of v: the element that
// RefinePred passes to its callback as rep. The second result is false if v is
// not tracked. The representative of a block is an element of the block; it
// does not change when the block is split by RefinePred or RefineKey, but Refine
// may choose another one.
func (p *Refinement[T]) Rep(v T) (T, bool) {
	i := p.indexOf(v)
	if i < 0 {
		var zero T
		return zero, false
	}
	return p.items[p.elems[p.blocks[p.block[i]].start]], true
}

// Apply calls head for one element of every block, and tail(first, other) for
// each of the other elements of the block, where first is the element that head
// was called with. The blocks are visited in the order of their ids; the order
// of the elements within a block is not specified.
func (p *Refinement[T]) Apply(head func(T), tail func(T, T)) {
	for _, bi := range p.blocks {
		first := p.items[p.elems[bi.start]]
		if head != nil {
			head(first)
		}
		if tail != nil {
			for q := bi.start + 1; q < bi.start+bi.size; q++ {
				tail(first, p.items[p.elems[q]])
			}
		}
	}
}

// Roots returns an iterator over one element of every block, in the order of
// the ids of the blocks.
func (p *Refinement[T]) Roots() iter.Seq[T] {
	return func(yield func(T) bool) {
		for _, bi := range p.blocks {
			if !yield(p.items[p.elems[bi.start]]) {
				return
			}
		}
	}
}

// RootElems returns the elements that Roots yields.
func (p *Refinement[T]) RootElems() []T {
	r := make([]T, 0, len(p.blocks))
	for e := range p.Roots() {
		r = append(r, e)
	}
	return r
}

// Block returns an iterator over the elements of the block of x (none if x is
// not tracked). The order is not specified. It takes time proportional to the
// size of the block.
func (p *Refinement[T]) Block(x T) iter.Seq[T] {
	return func(yield func(T) bool) {
		i := p.indexOf(x)
		if i < 0 {
			return
		}
		bi := p.blocks[p.block[i]]
		for q := bi.start; q < bi.start+bi.size; q++ {
			if !yield(p.items[p.elems[q]]) {
				return
			}
		}
	}
}

// BlockElems returns the elements of the block of x, or nil if x is not tracked.
func (p *Refinement[T]) BlockElems(x T) []T {
	i := p.indexOf(x)
	if i < 0 {
		return nil
	}
	bi := p.blocks[p.block[i]]
	r := make([]T, bi.size)
	for k := range r {
		r[k] = p.items[p.elems[bi.start+k]]
	}
	return r
}

// Blocks returns all blocks, in the order of their ids. The slices share one
// backing array.
func (p *Refinement[T]) Blocks() [][]T {
	all := make([]T, len(p.items))
	for q, i := range p.elems {
		all[q] = p.items[i]
	}
	r := make([][]T, len(p.blocks))
	for b, bi := range p.blocks {
		r[b] = all[bi.start : bi.start+bi.size : bi.start+bi.size]
	}
	return r
}
