package partition

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// ---------------------------------------------------------------------------
// Refinement by a splitter
// ---------------------------------------------------------------------------

// Refine splits every block B for which s contains some but not all elements
// into B ∩ s and B \ s. Elements that are not tracked are ignored and duplicates
// in s are harmless. It returns true if a block was split. It takes time
// proportional to len(s), independently of the size of the partition.
//
// The elements of B ∩ s form the new block; B \ s keeps the id of B. Refine may
// change the order of the elements within the blocks and thereby the
// representatives (see Rep).
func (p *Refinement[T]) Refine(s []T) bool {
	p.steps++

	// Move the splitter elements of every block to the front of its range.
	touched := p.sc.touched[:0]
	for _, v := range s {
		i := p.indexOf(v)
		if i < 0 {
			continue
		}
		b := p.block[i]
		bi := &p.blocks[b]
		if bi.size == 1 {
			continue // a singleton cannot be split
		}
		front := bi.start + bi.marked
		if p.pos[i] < front {
			continue // listed twice
		}
		if bi.marked == 0 {
			touched = append(touched, b)
		}
		p.swap(p.pos[i], front)
		bi.marked++
	}

	// The moved elements become a new block, unless they are the whole block.
	changed := false
	for _, b := range touched {
		m := p.blocks[b].marked
		p.blocks[b].marked = 0
		if m == p.blocks[b].size {
			continue // the block is contained in s: nothing to separate
		}
		start := p.blocks[b].start
		nb := p.newBlock(start, m) // may reallocate p.blocks
		p.blocks[b].start += m
		p.blocks[b].size -= m
		for q := start; q < start+m; q++ {
			p.block[p.elems[q]] = nb
		}
		if m > 1 {
			p.active = appendDoubling(p.active, nb)
		}
		changed = true
	}
	p.sc.touched = touched[:0]
	return changed
}

// ---------------------------------------------------------------------------
// Refinement by keys
// ---------------------------------------------------------------------------
//
// A step groups the elements of every block by a key, and splits the block into
// one block per distinct key. A block whose elements all have the same key is
// not split. The group of the representative of the block keeps the id of the
// block, so the representative stays where it is.
//
// Snapshot semantics. A step first computes the keys of all elements, and only
// then modifies the partition. While the callbacks run, the partition does not
// change, so a callback can compare an element with its representative, or look
// at the blocks of other elements, in terms of the partition at the beginning of
// the step: all elements of a block are judged against the same partition. (If
// the partition changed while the elements of one block were evaluated, they
// would be judged against different partitions, and equivalent elements could
// be separated.) The callbacks may call every method that only queries the
// partition.

// RefinePred performs one refinement step: the elements of a block are grouped
// by f(elem, rep), where rep is the representative of the block (see Rep). If f
// is false for the representative, the block splits into the elements for which
// f is true and the others. A block for which f has the same value for all
// elements is not split. RefinePred returns true if a block was split.
//
// A typical use is the minimization of a DFA: f(s, rep) is true if the
// acceptance of s and rep differ, or if the successors of s and rep under some
// letter are not Equivalent. Repeating RefinePred until it returns false yields
// the coarsest partition in which the states of a block are indistinguishable.
func (p *Refinement[T]) RefinePred(f func(elem, rep T) bool) bool {
	return refineStep(p, f, nil)
}

// RefineKey performs one refinement step: the elements of a block are grouped
// by key(elem). The key can be any comparable value, for example the signature
// of a state: its acceptance and the Class of its successors. Repeating
// RefineKey until it returns false is Moore's algorithm. A block for which key
// has the same value for all elements is not split. RefineKey returns true if a
// block was split.
//
// Compared to RefinePred, a step of RefineKey separates all elements of a block
// that differ, not only those that differ from the representative, so fewer
// steps are needed.
func (p *Refinement[T]) RefineKey[K comparable](key func(elem T) K) bool {
	return refineStep[T, K](p, nil, key)
}

// refineStep is the implementation of RefinePred and RefineKey. Exactly one of
// f (the key depends on the representative) and key is set.
func refineStep[T, K comparable](p *Refinement[T], f func(elem, rep T) K, key func(elem T) K) bool {
	p.steps++
	total := p.compactActive()
	if len(p.active) == 0 {
		return false // all blocks are singletons
	}
	ks := keyScratchFor[T, K](p)

	// Phase 1: compute the keys; the partition is not modified.
	evalKeys(p, ks.keys, total, f, key)

	// Phase 2: split the blocks. Blocks that this phase creates are appended to
	// p.active; they must not be looked at in this step (their keys have not
	// been computed), hence the fixed prefix.
	changed := false
	for _, b := range p.active[:len(p.active)] {
		if splitByKeys(p, ks, b) {
			changed = true
		}
	}
	return changed
}

// compactActive removes the blocks with a single element from p.active and
// returns the total number of elements of the remaining blocks.
func (p *Refinement[T]) compactActive() (elements int) {
	act := p.active[:0]
	for _, b := range p.active {
		if size := p.blocks[b].size; size > 1 {
			act = append(act, b)
			elements += size
		}
	}
	p.active = act
	return elements
}

// parallelThreshold is the number of elements below which a step evaluates the
// keys in the calling goroutine even if there are more workers: starting
// goroutines costs more than it saves.
const parallelThreshold = 2048

// evalKeys stores in keys[q] the key of the element at position q of elems, for
// all positions of the blocks in p.active (total is their size).
func evalKeys[T, K comparable](p *Refinement[T], keys []K, total int, f func(elem, rep T) K, key func(elem T) K) {
	workers := p.workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers == 1 || total < parallelThreshold {
		for _, b := range p.active {
			bi := p.blocks[b]
			evalRange(p, keys, bi.start, bi.start, bi.start+bi.size, f, key)
		}
		return
	}

	// Cut the blocks into pieces, so that a large block is shared by the
	// workers, and let the workers take the pieces one after the other.
	grain := max(256, total/(workers*8))
	pieces := p.sc.pieces[:0]
	for _, b := range p.active {
		bi := p.blocks[b]
		for lo := bi.start; lo < bi.start+bi.size; lo += grain {
			pieces = append(pieces, piece{rep: bi.start, lo: lo, hi: min(lo+grain, bi.start+bi.size)})
		}
	}
	p.sc.pieces = pieces
	parallelFor(len(pieces), workers, func(lo, hi int) {
		for _, pc := range pieces[lo:hi] {
			evalRange(p, keys, pc.rep, pc.lo, pc.hi, f, key)
		}
	})
}

// piece is a part of a block: the positions [lo, hi) of elems, where rep is the
// position of the representative of the block.
type piece struct{ rep, lo, hi int }

// evalRange computes the keys for the positions [lo, hi) of a block whose
// representative is at position rep.
func evalRange[T, K comparable](p *Refinement[T], keys []K, rep, lo, hi int, f func(elem, rep T) K, key func(elem T) K) {
	if key != nil {
		for q := lo; q < hi; q++ {
			keys[q] = key(p.items[p.elems[q]])
		}
		return
	}
	r := p.items[p.elems[rep]]
	for q := lo; q < hi; q++ {
		keys[q] = f(p.items[p.elems[q]], r)
	}
}

// splitByKeys splits block b if its elements do not all have the same key. It
// returns true if it did.
func splitByKeys[T, K comparable](p *Refinement[T], ks *keyScratch[K], b int) bool {
	bi := p.blocks[b]
	gid := p.sc.gidFor(bi.size)
	ng := ks.group(ks.keys[bi.start:bi.start+bi.size], gid)
	if ng == 1 {
		return false // all elements have the key of the representative
	}
	p.partition(b, gid, ng)
	return true
}

// partition reorders the elements of block b so that the elements of group 0
// come first, then those of group 1, and so on (the order within a group is
// kept), where gid[j] is the group of the j-th element of the block. Group 0
// keeps the block; the other groups become new blocks.
func (p *Refinement[T]) partition(b int, gid []int, groups int) {
	s, n := p.blocks[b].start, p.blocks[b].size

	// Counting sort of the elements by group.
	counts := p.sc.countsFor(2 * groups)
	sizes, cursor := counts[:groups], counts[groups:]
	clear(sizes)
	for _, g := range gid {
		sizes[g]++
	}
	off := 0
	for g, c := range sizes {
		cursor[g] = off
		off += c
	}
	buf := p.sc.bufFor(n)
	for j, g := range gid {
		buf[cursor[g]] = p.elems[s+j]
		cursor[g]++
	}
	for j, i := range buf {
		p.elems[s+j] = i
		p.pos[i] = s + j
	}

	// Register the blocks.
	p.blocks[b].size = sizes[0]
	off = s + sizes[0]
	for g := 1; g < groups; g++ {
		nb := p.newBlock(off, sizes[g])
		for q := off; q < off+sizes[g]; q++ {
			p.block[p.elems[q]] = nb
		}
		if sizes[g] > 1 {
			p.active = appendDoubling(p.active, nb)
		}
		off += sizes[g]
	}
}

// ---------------------------------------------------------------------------
// Memory that steps reuse
// ---------------------------------------------------------------------------

// stepScratch is the memory that steps reuse. It does not depend on the key type,
// except for ks.
type stepScratch struct {
	touched []int   // Refine: the blocks that contain splitter elements
	pieces  []piece // evalKeys: the work of the parallel workers
	gid     []int   // partition: the group of every element of the block to split
	counts  []int   // partition: group sizes and write cursors
	buf     []int   // partition: the reordered elements
	ks      any     // the *keyScratch[K] of the last RefineKey or RefinePred
}

func (sc *stepScratch) gidFor(n int) []int    { sc.gid = resized(sc.gid, n); return sc.gid }
func (sc *stepScratch) countsFor(n int) []int { sc.counts = resized(sc.counts, n); return sc.counts }
func (sc *stepScratch) bufFor(n int) []int    { sc.buf = resized(sc.buf, n); return sc.buf }

// maxLinearGroups is the number of groups up to which keyScratch.group finds the
// group of a key by a linear search among the distinct keys, which is faster
// than a map as long as there are few of them.
const maxLinearGroups = 8

// maxReusedGroups is the number of groups above which keyScratch.group does not
// keep its map: clearing a map costs time proportional to its capacity, which
// would be paid for every later block.
const maxReusedGroups = 256

// keyScratch is the scratch memory that depends on the type of the keys.
type keyScratch[K comparable] struct {
	keys     []K       // keys[q] is the key of the element at position q of elems
	distinct []K       // group: the distinct keys of a small block
	ids      map[K]int // group: the group of every key of a large block
}

// keyScratchFor returns the scratch memory of p for keys of type K.
func keyScratchFor[T, K comparable](p *Refinement[T]) *keyScratch[K] {
	ks, _ := p.sc.ks.(*keyScratch[K])
	if ks == nil {
		ks = new(keyScratch[K])
		p.sc.ks = ks
	}
	if n := len(p.items); cap(ks.keys) < n {
		ks.keys = make([]K, n)
	} else {
		ks.keys = ks.keys[:n]
	}
	return ks
}

// group stores in gid[j] the number of the group of keys[j] and returns the
// number of groups. Elements with equal keys are in the same group, and the
// groups are numbered in the order of their first element, so the group of
// keys[0], the key of the representative, is 0.
//
// In practice, most elements of a block have the key of the representative, and
// there are few other keys; both are handled without a map.
func (ks *keyScratch[K]) group(keys []K, gid []int) int {
	first := keys[0]
	distinct := append(ks.distinct[:0], first) // distinct[g] is the key of group g
	ids := ks.ids                              // key -> group, used when there are many groups
	for j, k := range keys {
		if k == first {
			gid[j] = 0
			continue
		}
		g := -1
		if ids == nil {
			for x := 1; x < len(distinct); x++ {
				if distinct[x] == k {
					g = x
					break
				}
			}
		} else if x, ok := ids[k]; ok {
			g = x
		}
		if g >= 0 {
			gid[j] = g
			continue
		}
		g = len(distinct)
		distinct = append(distinct, k)
		gid[j] = g
		switch {
		case ids != nil:
			ids[k] = g
		case len(distinct) > maxLinearGroups: // too many for a linear search: use a map
			if ks.ids == nil {
				ks.ids = make(map[K]int)
			}
			ids = ks.ids
			for x, dk := range distinct {
				ids[dk] = x
			}
		}
	}
	n := len(distinct)
	clear(distinct) // do not keep the keys alive
	ks.distinct = distinct[:0]
	if ids != nil {
		if n > maxReusedGroups {
			ks.ids = nil
		} else {
			clear(ids)
		}
	}
	return n
}

// ---------------------------------------------------------------------------
// Functions that refine until the partition is stable
// ---------------------------------------------------------------------------

// Refine refines the trivial partition over elems by the splitters, one after
// the other. Afterwards, Refine calls head for one element of each block and
// tail(first, other) for the remaining elements of the block, as Apply does.
func Refine[T comparable](head func(T), tail func(T, T), elems []T, splits ...[]T) {
	p := NewRefinement(elems)
	for _, s := range splits {
		p.Refine(s)
	}
	p.Apply(head, tail)
}

// RefinePred refines the trivial partition over elems with RefinePred steps
// until the partition is stable, and then calls head and tail as Apply does.
// pred receives the partition p so that it can compare an element with its
// representative in terms of the partition, for instance with p.Equivalent. The
// partition does not change while pred is called (see the comment on snapshot
// semantics). For several workers, use the method with SetWorkers.
func RefinePred[T comparable](head func(T), tail func(T, T), elems []T, pred func(p *Refinement[T], elem, rep T) bool) {
	p := NewRefinement(elems)
	f := func(elem, rep T) bool { return pred(p, elem, rep) }
	for p.RefinePred(f) {
	}
	p.Apply(head, tail)
}

// RefineKey refines the trivial partition over elems with RefineKey steps
// (Moore's algorithm) until the partition is stable, and then calls head and
// tail as Apply does. key receives the partition p so that it can use p.Class.
func RefineKey[T, K comparable](head func(T), tail func(T, T), elems []T, key func(p *Refinement[T], elem T) K) {
	p := NewRefinement(elems)
	f := func(elem T) K { return key(p, elem) }
	for p.RefineKey(f) {
	}
	p.Apply(head, tail)
}

// parallelFor runs body over [0, n) in dynamically scheduled chunks, which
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
