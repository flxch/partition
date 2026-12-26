package partition

// White-box test of the representation of Refinement: after every operation of
// random sequences, the invariants of the data structure must hold.

import (
	"math/rand"
	"testing"
)

// checkInvariants verifies the representation of p, see the comment on Refinement.
func checkInvariants[T comparable](t *testing.T, p *Refinement[T], what string) {
	t.Helper()
	n := len(p.items)
	if len(p.elems) != n || len(p.pos) != n || len(p.block) != n {
		t.Fatalf("%s: lengths elems=%d pos=%d block=%d, want %d", what, len(p.elems), len(p.pos), len(p.block), n)
	}

	// elems is a permutation, and pos is its inverse.
	seen := make([]bool, n)
	for q, i := range p.elems {
		if i < 0 || i >= n || seen[i] {
			t.Fatalf("%s: elems is not a permutation (position %d holds %d)", what, q, i)
		}
		seen[i] = true
		if p.pos[i] != q {
			t.Fatalf("%s: pos[%d] = %d, but elems[%d] = %d", what, i, p.pos[i], q, i)
		}
	}

	// The blocks are disjoint non-empty ranges that cover elems, and block[]
	// agrees with them.
	covered := make([]bool, n)
	total := 0
	for b, bi := range p.blocks {
		if bi.size < 1 {
			t.Fatalf("%s: block %d is empty", what, b)
		}
		if bi.marked != 0 {
			t.Fatalf("%s: block %d has marked=%d between steps", what, b, bi.marked)
		}
		if bi.start < 0 || bi.start+bi.size > n {
			t.Fatalf("%s: block %d has the range [%d,%d) outside [0,%d)", what, b, bi.start, bi.start+bi.size, n)
		}
		for q := bi.start; q < bi.start+bi.size; q++ {
			if covered[q] {
				t.Fatalf("%s: position %d belongs to two blocks", what, q)
			}
			covered[q] = true
			if p.block[p.elems[q]] != b {
				t.Fatalf("%s: the element at position %d is in block %d but block[] says %d", what, q, b, p.block[p.elems[q]])
			}
		}
		total += bi.size
	}
	if total != n {
		t.Fatalf("%s: the blocks hold %d elements, want %d", what, total, n)
	}

	// Every block with more than one element is in the active list, exactly once;
	// the list may also hold blocks that shrank to one element.
	inActive := map[int]int{}
	for _, b := range p.active {
		if b < 0 || b >= len(p.blocks) {
			t.Fatalf("%s: active holds the invalid block id %d", what, b)
		}
		inActive[b]++
		if inActive[b] > 1 {
			t.Fatalf("%s: block %d is in the active list twice", what, b)
		}
	}
	for b, bi := range p.blocks {
		if bi.size > 1 && inActive[b] != 1 {
			t.Fatalf("%s: block %d has %d elements but is not in the active list", what, b, bi.size)
		}
	}
}

func TestRefinementInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for round := 0; round < 300; round++ {
		n := rng.Intn(60) // includes the empty partition
		if round%50 == 0 {
			n = 3000 // large enough for the parallel evaluation
		}
		p := NewRefinementInt(n)
		checkInvariants(t, p, "new")
		for op := 0; op < 25; op++ {
			seed := rng.Intn(1 << 20)
			p.SetWorkers(1 + rng.Intn(4))
			var what string
			switch rng.Intn(6) {
			case 0, 1:
				what = "Refine"
				var s []int
				for k := rng.Intn(n + 1); k > 0; k-- {
					s = append(s, rng.Intn(n+2)-1) // duplicates and untracked values
				}
				p.Refine(s)
			case 2:
				what = "RefinePred"
				p.RefinePred(func(e, r int) bool { return seqHashInternal(e, r, seed)%3 == 0 })
			case 3:
				what = "RefineKey"
				p.RefineKey(func(e int) int { return seqHashInternal(e, 0, seed) % 4 })
			case 4:
				what = "RefineKey (representative)"
				p.RefineKey(func(e int) int { r, _ := p.Rep(e); return seqHashInternal(e, r, seed) % 3 })
			case 5:
				if rng.Intn(4) == 0 {
					what = "Reset"
					p.Reset()
				} else {
					what = "Refine (single)"
					p.Refine([]int{rng.Intn(n + 1)})
				}
			}
			checkInvariants(t, p, what)
		}
	}
}

func seqHashInternal(a, b, seed int) int {
	h := uint32(a)*2654435761 ^ uint32(b)*40503 ^ uint32(seed)*97
	h ^= h >> 13
	h *= 0x5bd1e995
	h ^= h >> 15
	return int(h & 0x7fffffff)
}

// The key steps keep the elements of a block in input order, which makes the
// representative the first element in the input.
func TestKeyStepsKeepInputOrderWithinBlocks(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	p := NewRefinementInt(500)
	for step := 0; step < 10; step++ {
		seed := rng.Intn(100)
		p.RefineKey(func(e int) int { return seqHashInternal(e, step, seed) % 3 })
		for b, bi := range p.blocks {
			for q := bi.start + 1; q < bi.start+bi.size; q++ {
				if p.elems[q-1] >= p.elems[q] {
					t.Fatalf("step %d: block %d is not in input order", step, b)
				}
			}
		}
	}
}
