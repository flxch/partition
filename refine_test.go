package partition_test

import (
	"math/rand"
	"reflect"
	"slices"
	"sort"
	"sync/atomic"
	"testing"

	"github.com/flxch/partition"
)

// Tests of the sequential Refinement. They use the helpers of par_refine_test.go
// (dfa, randomDFA, chainDFA, cycleCopiesDFA, normalize, collectBlocks, ints).

// ---------------------------------------------------------------------------
// A naive reference model: block labels per element index
// ---------------------------------------------------------------------------

type seqModel struct {
	lab  []int
	next int
}

func newSeqModel(n int) *seqModel { return &seqModel{lab: make([]int, n), next: 1} }

func (m *seqModel) count() int {
	seen := map[int]bool{}
	for _, l := range m.lab {
		seen[l] = true
	}
	return len(seen)
}

// groupBy splits every block whose elements do not all have the same key into
// one block per key. It returns true if a block was split.
func (m *seqModel) groupBy(key func(i int) int) bool {
	n := len(m.lab)
	keys := make([]int, n)
	for i := range keys {
		keys[i] = key(i)
	}
	first := map[int]int{}
	mixed := map[int]bool{}
	for i, l := range m.lab {
		if k0, ok := first[l]; !ok {
			first[l] = keys[i]
		} else if k0 != keys[i] {
			mixed[l] = true
		}
	}
	if len(mixed) == 0 {
		return false
	}
	ids := map[[2]int]int{}
	lab := make([]int, n)
	for i, l := range m.lab {
		if !mixed[l] {
			lab[i] = l
			continue
		}
		g := [2]int{l, keys[i]}
		id, ok := ids[g]
		if !ok {
			id = m.next
			m.next++
			ids[g] = id
		}
		lab[i] = id
	}
	m.lab = lab
	return true
}

// seqCanon renames labels in order of first occurrence.
func seqCanon(lab []int) []int {
	m := map[int]int{}
	out := make([]int, len(lab))
	for i, l := range lab {
		if _, ok := m[l]; !ok {
			m[l] = len(m)
		}
		out[i] = m[l]
	}
	return out
}

// classes returns the class (block id) of every element, in index order.
func classes(p *partition.Refinement[int], elems []int) []int {
	out := make([]int, len(elems))
	for i, e := range elems {
		out[i] = p.Class(e)
	}
	return out
}

func seqHash(a, b, seed int) int {
	h := uint32(a)*2654435761 ^ uint32(b)*40503 ^ uint32(seed)*97
	h ^= h >> 13
	h *= 0x5bd1e995
	h ^= h >> 15
	return int(h & 0x7fffffff)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func b2u(b bool) uint64 { return uint64(b2i(b)) }

// sorted returns a sorted copy.
func sorted[S ~[]E, E int | string](s S) S {
	c := slices.Clone(s)
	slices.Sort(c)
	return c
}

// blockSets returns the blocks as sorted slices, ordered by their smallest
// element: a form that does not depend on the order inside blocks or of blocks.
func blockSets(blocks [][]int) [][]int {
	out := make([][]int, len(blocks))
	for i, b := range blocks {
		out[i] = sorted(b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// checkClasses verifies that the classes of the elements are the ids 0..Count-1,
// and that two elements have the same class iff they are Equivalent.
func checkClasses(t *testing.T, p *partition.Refinement[int], elems []int) {
	t.Helper()
	cl := classes(p, elems)
	seen := map[int]bool{}
	for i, c := range cl {
		if c < 0 || c >= p.Count() {
			t.Fatalf("Class(%d) = %d is not in [0, %d)", elems[i], c, p.Count())
		}
		seen[c] = true
	}
	if len(seen) != p.Count() {
		t.Fatalf("%d distinct classes, Count = %d", len(seen), p.Count())
	}
	for i := range elems {
		j := (i*5 + 3) % len(elems)
		if (cl[i] == cl[j]) != p.Equivalent(elems[i], elems[j]) {
			t.Fatalf("Class and Equivalent disagree on %d,%d", elems[i], elems[j])
		}
	}
}

// ---------------------------------------------------------------------------
// Random operations against the model
// ---------------------------------------------------------------------------

// Random sequences of all operations (sequential and parallel workers, dense and
// generic constructor, Reset) must agree with the model after every step. The
// callbacks verify that the partition does not change while a step is evaluated
// and that every element of a block gets the same representative, which is an
// element of the block.
func TestSeqRandomOperationsAgainstModel(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for round := 0; round < 400; round++ {
		n := 1 + rng.Intn(40)
		dense := round%2 == 0
		var elems []int
		var p *partition.Refinement[int]
		if dense {
			elems = ints(n)
			p = partition.NewRefinementInt(n)
		} else {
			elems = rng.Perm(n) // positions differ from values
			p = partition.NewRefinement(elems)
		}
		pos := map[int]int{}
		for i, e := range elems {
			pos[e] = i
		}
		m := newSeqModel(n)

		for op := 0; op < 14; op++ {
			seed := rng.Intn(1 << 20)
			pre := append([]int(nil), m.lab...) // the partition at the start of the step
			countBefore := p.Count()

			// The representatives as the partition reports them.
			repIdx := make([]int, n)
			for i := range elems {
				r, ok := p.Rep(elems[i])
				if !ok {
					t.Fatalf("round %d: Rep(%d) not found", round, elems[i])
				}
				repIdx[i] = pos[r]
				if pre[repIdx[i]] != pre[i] {
					t.Fatalf("round %d: the representative of %d is not in its block", round, elems[i])
				}
			}
			for i := range elems {
				if repIdx[repIdx[i]] != repIdx[i] {
					t.Fatalf("round %d: the representative of a block must be its own representative", round)
				}
			}

			// check runs inside callbacks.
			check := func(elem, rep int) {
				i, r := pos[elem], pos[rep]
				if r != repIdx[i] {
					t.Errorf("round %d: rep of %d is %d, Rep says %d", round, elem, rep, elems[repIdx[i]])
				}
				j := (i*7 + seed) % n
				if p.Equivalent(elem, elems[j]) != (pre[i] == pre[j]) {
					t.Errorf("round %d: the partition changed during the step (Equivalent(%d,%d))", round, elem, elems[j])
				}
				if p.Count() != countBefore {
					t.Errorf("round %d: Count changed during the step", round)
				}
			}
			predF := func(e, r int) bool { return seqHash(e, r, seed)%3 == 0 }
			keyF := func(e int) [2]int { return [2]int{seqHash(e, 0, seed) % 3, seqHash(e, 1, seed) % 2} }
			repKeyF := func(e, r int) int { return seqHash(e, r, seed) % 4 }
			rank := func(k [2]int) int { return k[0]*2 + k[1] }

			workers := 1
			kind := rng.Intn(11)
			if kind%2 == 0 && kind > 0 {
				workers = 3
			}
			p.SetWorkers(workers)

			var changed, want bool
			switch kind {
			case 0: // splitter with duplicates and untracked elements
				var s []int
				inSet := make([]bool, n)
				for k := rng.Intn(2 * n); k > 0; k-- {
					e := elems[rng.Intn(n)]
					s = append(s, e)
					inSet[pos[e]] = true
					if rng.Intn(3) == 0 {
						s = append(s, e) // duplicate
					}
				}
				s = append(s, -1, n+5)
				changed = p.Refine(s)
				want = m.groupBy(func(i int) int { return b2i(inSet[i]) })
			case 1, 2:
				changed = p.RefinePred(func(e, r int) bool { check(e, r); return predF(e, r) })
				want = m.groupBy(func(i int) int { return b2i(predF(elems[i], elems[repIdx[i]])) })
			case 3, 4:
				changed = p.RefineKey(func(e int) [2]int { check(e, elems[repIdx[pos[e]]]); return keyF(e) })
				want = m.groupBy(func(i int) int { return rank(keyF(elems[i])) })
			case 5, 6: // a key that depends on the representative
				changed = p.RefineKey(func(e int) int {
					r, _ := p.Rep(e)
					check(e, r)
					return repKeyF(e, r)
				})
				want = m.groupBy(func(i int) int { return repKeyF(elems[i], elems[repIdx[i]]) })
			case 7: // a block whose elements all get the same key must not split
				c := 1 + rng.Intn(5)
				changed = p.RefineKey(func(e int) int { return c })
				want = false
			case 8:
				changed = p.RefinePred(func(e, r int) bool { return true })
				want = false
			case 9:
				p.Reset()
				m = newSeqModel(n)
				changed, want = false, false
				if p.Count() != min(n, 1) || p.Steps() != 0 {
					t.Fatalf("round %d: Reset left Count=%d Steps=%d", round, p.Count(), p.Steps())
				}
			case 10: // a splitter that contains everything: no split
				changed = p.Refine(elems)
				want = false
			}

			if changed != want {
				t.Fatalf("round %d op %d (kind %d): changed=%v, model says %v", round, op, kind, changed, want)
			}
			if p.Count() != m.count() {
				t.Fatalf("round %d op %d (kind %d): Count=%d, model has %d blocks", round, op, kind, p.Count(), m.count())
			}
			if got := seqCanon(classes(p, elems)); !reflect.DeepEqual(got, seqCanon(m.lab)) {
				t.Fatalf("round %d op %d (kind %d): partition %v, model %v", round, op, kind, got, seqCanon(m.lab))
			}
			checkClasses(t, p, elems)
			sizes := map[int]int{}
			for _, l := range m.lab {
				sizes[l]++
			}
			for i := 0; i < n; i++ {
				j := rng.Intn(n)
				if p.Equivalent(elems[i], elems[j]) != (m.lab[i] == m.lab[j]) {
					t.Fatalf("round %d: Equivalent(%d,%d) wrong", round, elems[i], elems[j])
				}
				if p.Size(elems[i]) != sizes[m.lab[i]] {
					t.Fatalf("round %d: Size(%d)=%d, want %d", round, elems[i], p.Size(elems[i]), sizes[m.lab[i]])
				}
			}
		}
		// Apply and Blocks must report exactly the blocks of the model.
		want := blockSets(labelBlocks(m.lab))
		got := blockSets(mapBlocks(collectBlocks(p.Apply), pos))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: Apply reports %v, model %v", round, got, want)
		}
		if got := blockSets(mapBlocks(p.Blocks(), pos)); !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: Blocks reports %v, model %v", round, got, want)
		}
	}
}

// mapBlocks translates blocks of element values into blocks of indices.
func mapBlocks(blocks [][]int, pos map[int]int) [][]int {
	out := make([][]int, len(blocks))
	for i, b := range blocks {
		for _, e := range b {
			out[i] = append(out[i], pos[e])
		}
	}
	return out
}

func labelBlocks(lab []int) [][]int {
	idx := map[int]int{}
	var out [][]int
	for i, l := range lab {
		j, ok := idx[l]
		if !ok {
			j = len(out)
			idx[l] = j
			out = append(out, nil)
		}
		out[j] = append(out[j], i)
	}
	return out
}

// ---------------------------------------------------------------------------
// Regression tests for defects of earlier implementations
// ---------------------------------------------------------------------------

// A splitter that contains a whole block separates nothing.
func TestSeqSplitterContainingWholeBlock(t *testing.T) {
	p := partition.NewRefinementInt(4)
	if p.Refine([]int{0, 1, 2, 3}) || p.Count() != 1 {
		t.Fatalf("a splitter with all elements must not split (Count=%d)", p.Count())
	}
	if !p.Refine([]int{0, 1}) || p.Count() != 2 {
		t.Fatal("splitting {0,1} off must work")
	}
	if p.Refine([]int{0, 1}) || p.Refine([]int{2, 3, 0, 1}) || p.Count() != 2 {
		t.Fatal("splitters that contain whole blocks must not split")
	}
}

// If every element of a block gets the same key, the block is not split.
func TestSeqUniformKeysDoNotSplit(t *testing.T) {
	p := partition.NewRefinementInt(6)
	for i := 0; i < 3; i++ {
		if p.RefinePred(func(e, r int) bool { return true }) ||
			p.RefineKey(func(e int) string { return "same" }) ||
			p.RefineKey(func(e int) int { r, _ := p.Rep(e); return r }) { // the representative is the same for all
			t.Fatal("a uniform key must not split a block")
		}
	}
	if p.Count() != 1 {
		t.Fatalf("Count = %d, want 1", p.Count())
	}
}

// An element that is listed twice in the splitter is moved once.
func TestSeqDuplicatesInSplitter(t *testing.T) {
	p := partition.NewRefinementInt(6)
	p.Refine([]int{1, 2, 1})
	if p.Count() != 2 || !p.Equivalent(1, 2) || p.Equivalent(1, 0) || !p.Equivalent(0, 5) {
		t.Fatalf("Refine([1 2 1]) must give {1,2} and the rest; Count=%d", p.Count())
	}
}

// The representative is an element of the block, also after the element that was
// the representative has been split off.
func TestSeqRepresentativeIsAlwaysAMember(t *testing.T) {
	p := partition.NewRefinement([]int{5, 3, 9, 1, 7})
	reps := map[int]bool{}
	p.RefinePred(func(e, r int) bool { reps[r] = true; return false })
	if !reflect.DeepEqual(reps, map[int]bool{5: true}) {
		t.Fatalf("representatives %v, want only 5 (the first element)", reps)
	}
	p.Refine([]int{5}) // splits off the former representative
	reps = map[int]bool{}
	p.RefinePred(func(e, r int) bool {
		reps[r] = true
		if !p.Equivalent(e, r) {
			t.Errorf("representative %d is not in the block of %d", r, e)
		}
		return false
	})
	if len(reps) != 1 || reps[5] {
		t.Fatalf("representatives %v: want one representative that is not 5", reps)
	}
}

// As long as only RefinePred and RefineKey are used, the elements of a block stay
// in input order, so the representative is the first element of the block in the
// input.
func TestSeqRepresentativeIsFirstInInputOrderForKeySteps(t *testing.T) {
	rng := rand.New(rand.NewSource(21))
	for round := 0; round < 50; round++ {
		n := 2 + rng.Intn(60)
		elems := rng.Perm(n)
		p := partition.NewRefinement(elems)
		for step := 0; step < 6; step++ {
			seed := rng.Intn(1000)
			p.RefineKey(func(e int) int { return seqHash(e, step, seed) % 3 })
			first := map[int]int{} // class -> smallest index
			for i, e := range elems {
				c := p.Class(e)
				if _, ok := first[c]; !ok {
					first[c] = i
				}
			}
			for i, e := range elems {
				r, _ := p.Rep(e)
				if r != elems[first[p.Class(e)]] {
					t.Fatalf("round %d step %d: Rep(%d) = %d, want the first element of the block in input order, %d (index %d)", round, step, e, r, elems[first[p.Class(e)]], i)
				}
			}
		}
	}
}

// Reset must give back a clean partition that can be refined again.
func TestSeqResetRestoresCleanState(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	const n = 40
	p := partition.NewRefinementInt(n)
	for cycle := 0; cycle < 30; cycle++ {
		m := newSeqModel(n)
		for op := 0; op < 8; op++ {
			var s []int
			inSet := make([]bool, n)
			for k := rng.Intn(n); k > 0; k-- {
				e := rng.Intn(n)
				s = append(s, e)
				inSet[e] = true
			}
			p.Refine(s)
			m.groupBy(func(i int) int { return b2i(inSet[i]) })
			if got := seqCanon(classes(p, ints(n))); !reflect.DeepEqual(got, seqCanon(m.lab)) || p.Count() != m.count() {
				t.Fatalf("cycle %d op %d: partition differs from the model after Reset", cycle, op)
			}
		}
		p.Reset()
		if p.Count() != 1 || p.Size(0) != n || !p.Equivalent(0, n-1) || p.Steps() != 0 {
			t.Fatalf("cycle %d: Reset did not restore the trivial partition", cycle)
		}
	}
}

// While a step is evaluated, the partition does not change: callbacks see the
// same number of blocks for every element.
func TestSeqPartitionIsFrozenDuringStep(t *testing.T) {
	p := partition.NewRefinementInt(12)
	p.Refine([]int{0, 1, 2, 3, 4, 5})
	counts := map[int]int{}
	p.RefinePred(func(e, r int) bool {
		counts[p.Count()]++
		return e%2 == 1 && e != r
	})
	if len(counts) != 1 || counts[2] == 0 {
		t.Fatalf("Count seen in callbacks: %v, want only 2", counts)
	}
	if p.Count() != 4 {
		t.Fatalf("after the step Count = %d, want 4", p.Count())
	}
}

// A step only evaluates the elements of blocks with more than one element:
// singletons cannot be split.
func TestSeqStepsSkipSingletons(t *testing.T) {
	p := partition.NewRefinementInt(1000)
	// Split into singletons, except {10,11,12} and {500,501}.
	p.Refine([]int{10, 11, 12})
	p.Refine([]int{500, 501})
	for e := 0; e < 1000; e++ {
		switch e {
		case 10, 11, 12, 500, 501:
		default:
			p.Refine([]int{e})
		}
	}
	if p.Count() != 995+2 {
		t.Fatalf("Count = %d, want 997", p.Count())
	}
	calls := 0
	p.RefinePred(func(e, r int) bool { calls++; return false })
	if calls != 5 {
		t.Fatalf("%d callback calls, want 5 (the elements of the two blocks with more than one element)", calls)
	}
	calls = 0
	p.RefineKey(func(e int) int { calls++; return 0 })
	if calls != 5 {
		t.Fatalf("%d key calls, want 5", calls)
	}
}

// Queries do not modify the partition, so callbacks may call all of them, also
// with several workers.
func TestSeqQueriesInsideCallbacks(t *testing.T) {
	const n = 5000 // large enough for the workers to run in parallel
	rng := rand.New(rand.NewSource(8))
	d := randomDFA(rng, n, 2, 0.5)
	for _, workers := range []int{1, 4} {
		p := partition.NewRefinementInt(n)
		p.SetWorkers(workers)
		var calls atomic.Int64
		p.RefineKey(func(s int) [3]int {
			calls.Add(1)
			if s%251 == 0 { // the queries that look at the whole partition are expensive
				blocks := p.Blocks() // allowed: only reads
				steps := p.Steps()
				var roots int
				for range p.Roots() {
					roots++
				}
				p.Apply(func(int) {}, func(int, int) {})
				_ = p.BlockElems(s)
				if roots != p.Count() || len(blocks) != p.Count() || steps != 1 {
					t.Errorf("a query inside a callback saw a changing partition (roots=%d blocks=%d count=%d steps=%d)", roots, len(blocks), p.Count(), steps)
				}
			}
			return [3]int{b2i(d.acc[s]), p.Class(d.delta[s][0]), p.Class(d.delta[s][1])}
		})
		if int(calls.Load()) != n {
			t.Fatalf("workers=%d: %d key calls, want %d", workers, calls.Load(), n)
		}
	}
}

// ---------------------------------------------------------------------------
// DFA minimization: the motivating use
// ---------------------------------------------------------------------------

// dfaPred: a state differs from the representative of its block in acceptance or
// in the block of a successor.
func dfaPred(d dfa, p *partition.Refinement[int]) func(s, r int) bool {
	return func(s, r int) bool {
		if d.acc[s] != d.acc[r] {
			return true
		}
		for a := range d.delta[s] {
			if !p.Equivalent(d.delta[s][a], d.delta[r][a]) {
				return true
			}
		}
		return false
	}
}

// dfaKey: the signature of a state (Moore's algorithm).
func dfaKey(d dfa, p *partition.Refinement[int]) func(s int) partition.Key {
	return func(s int) partition.Key {
		parts := []uint64{b2u(d.acc[s])}
		for _, succ := range d.delta[s] {
			parts = append(parts, uint64(p.Class(succ)))
		}
		return partition.MakeKey(parts...)
	}
}

// dfaRepKey: a partial signature relative to the representative (0 for states
// that behave like it, otherwise a number that tells the first difference). It
// uses Rep and shows that a key may depend on the representative.
func dfaRepKey(d dfa, p *partition.Refinement[int]) func(s int) int {
	return func(s int) int {
		r, _ := p.Rep(s)
		if d.acc[s] != d.acc[r] {
			return 1
		}
		for a := range d.delta[s] {
			if !p.Equivalent(d.delta[s][a], d.delta[r][a]) {
				return 2 + p.Class(d.delta[s][a])
			}
		}
		return 0
	}
}

func minimizeWith(d dfa, p *partition.Refinement[int], how string) {
	switch how {
	case "RefinePred":
		for p.RefinePred(dfaPred(d, p)) {
		}
	case "RefineKey":
		for p.RefineKey(dfaKey(d, p)) {
		}
	case "RefineKey+Rep":
		for p.RefineKey(dfaRepKey(d, p)) {
		}
	}
}

var minimizeHows = []string{"RefinePred", "RefineKey", "RefineKey+Rep"}

func TestSeqDFAMinimization(t *testing.T) {
	rng := rand.New(rand.NewSource(2025))
	for round := 0; round < 120; round++ {
		n := 2 + rng.Intn(120)
		k := 1 + rng.Intn(3)
		d := randomDFA(rng, n, k, 0.3)
		want := d.mooreReference()
		for _, dense := range []bool{true, false} {
			for _, how := range minimizeHows {
				for _, workers := range []int{1, 4} {
					var p *partition.Refinement[int]
					if dense {
						p = partition.NewRefinementInt(n)
					} else {
						p = partition.NewRefinement(ints(n))
					}
					p.SetWorkers(workers)
					minimizeWith(d, p, how)
					if got := normalize(n, p.Blocks()); !reflect.DeepEqual(got, want) {
						t.Fatalf("round %d dense=%v %s workers=%d: differs from Moore", round, dense, how, workers)
					}
				}
			}
		}
	}
}

// The parallel evaluation starts at a few thousand elements (2048): test it on
// inputs that are large enough, with large blocks that the workers share and with
// many small blocks. RefinePred needs many more steps than RefineKey, so it runs
// on smaller inputs, just above the threshold.
func TestSeqDFAMinimizationParallelEvaluation(t *testing.T) {
	rng := rand.New(rand.NewSource(404))
	type input struct {
		name string
		d    dfa
		how  []string
	}
	inputs := []input{
		{"random", randomDFA(rng, 5000, 2, 0.5), []string{"RefineKey", "RefineKey+Rep"}},
		{"random(small)", randomDFA(rng, 2600, 2, 0.5), []string{"RefinePred"}},
		{"copies", cycleCopiesDFA(7, 800), []string{"RefineKey", "RefineKey+Rep"}}, // 5600 states, 7 classes: large blocks
		{"copies(small)", cycleCopiesDFA(7, 400), []string{"RefinePred"}},
		{"chain", chainDFA(2600), []string{"RefineKey"}}, // one split per step
	}
	for _, in := range inputs {
		n := len(in.d.acc)
		want := in.d.mooreReference()
		for _, how := range in.how {
			workers := []int{1, 2, 4, 0}
			if in.name == "chain" {
				workers = []int{1, 4} // thousands of steps: every worker count costs seconds under the race detector
			}
			for _, workers := range workers {
				p := partition.NewRefinementInt(n)
				p.SetWorkers(workers)
				minimizeWith(in.d, p, how)
				if got := normalize(n, p.Blocks()); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s %s workers=%d: differs from Moore", in.name, how, workers)
				}
			}
		}
	}
}

// The functions that refine until the partition is stable hand the partition to
// the callback, which is what makes DFA minimization possible with them.
func TestSeqTopLevelFunctionsMinimizeDFA(t *testing.T) {
	rng := rand.New(rand.NewSource(77))
	for round := 0; round < 40; round++ {
		n := 2 + rng.Intn(100)
		d := randomDFA(rng, n, 2, 0.4)
		want := d.mooreReference()
		runs := map[string]func(head func(int), tail func(int, int)){
			"RefinePred": func(h func(int), tl func(int, int)) {
				partition.RefinePred(h, tl, ints(n), func(p *partition.Refinement[int], s, r int) bool {
					return dfaPred(d, p)(s, r)
				})
			},
			"RefineKey": func(h func(int), tl func(int, int)) {
				partition.RefineKey(h, tl, ints(n), func(p *partition.Refinement[int], s int) partition.Key {
					return dfaKey(d, p)(s)
				})
			},
		}
		for name, run := range runs {
			if got := normalize(n, collectBlocks(run)); !reflect.DeepEqual(got, want) {
				t.Fatalf("round %d: %s differs from Moore", round, name)
			}
		}
	}
}

func TestSeqTopLevelRefineAndEmpty(t *testing.T) {
	blocks := collectBlocks(func(h func(int), tl func(int, int)) {
		partition.Refine(h, tl, ints(8), []int{0, 1, 2, 3}, []int{0, 1, 4, 5})
	})
	if got := blockSets(blocks); !reflect.DeepEqual(got, [][]int{{0, 1}, {2, 3}, {4, 5}, {6, 7}}) {
		t.Fatalf("Refine: %v", got)
	}
	called := false
	mark := func(int) { called = true }
	partition.Refine(mark, nil, nil, []int{1})
	partition.RefinePred(mark, nil, nil, func(*partition.Refinement[int], int, int) bool { return true })
	partition.RefineKey(mark, nil, nil, func(*partition.Refinement[int], int) int { return 1 })
	if called {
		t.Fatal("empty input must not call head")
	}
}

// ---------------------------------------------------------------------------
// Queries and edge cases
// ---------------------------------------------------------------------------

func TestSeqClass(t *testing.T) {
	p := partition.NewRefinementInt(6)
	p.Refine([]int{0, 1})
	p.Refine([]int{2})
	checkClasses(t, p, ints(6))
	if p.Class(-1) != -1 || p.Class(6) != -1 {
		t.Fatal("untracked elements have class -1")
	}
	// A block keeps its id when it is split; the new block gets the next id.
	before := p.Class(5)
	p.Refine([]int{3, 4})
	if p.Class(5) != before || p.Class(3) != p.Count()-1 || p.Class(3) != p.Class(4) {
		t.Fatalf("ids after a split: Class(5)=%d (was %d), Class(3)=%d, Count=%d", p.Class(5), before, p.Class(3), p.Count())
	}
}

func TestSeqQueries(t *testing.T) {
	p := partition.NewRefinement([]string{"a", "b", "c", "d", "e"})
	p.Refine([]string{"b", "d", "x"})
	if p.Len() != 5 || p.Count() != 2 || p.Size("a") != 3 || p.Size("b") != 2 || p.Size("x") != 0 {
		t.Fatalf("Len=%d Count=%d Size(a)=%d Size(b)=%d Size(x)=%d", p.Len(), p.Count(), p.Size("a"), p.Size("b"), p.Size("x"))
	}
	if !reflect.DeepEqual(p.Elems(), []string{"a", "b", "c", "d", "e"}) {
		t.Fatalf("Elems = %v", p.Elems())
	}
	if p.Equivalent("a", "b") || !p.Equivalent("a", "e") || p.Equivalent("a", "x") || p.Equivalent("x", "x") {
		t.Fatal("Equivalent wrong")
	}
	if got := sorted(p.BlockElems("d")); !reflect.DeepEqual(got, []string{"b", "d"}) {
		t.Fatalf("BlockElems(d) = %v", got)
	}
	if p.BlockElems("x") != nil {
		t.Fatal("BlockElems of an untracked element must be nil")
	}
	var viaIter []string
	for e := range p.Block("c") {
		viaIter = append(viaIter, e)
	}
	if !reflect.DeepEqual(sorted(viaIter), []string{"a", "c", "e"}) {
		t.Fatalf("Block(c) = %v", viaIter)
	}
	for range p.Block("x") {
		t.Fatal("Block of an untracked element must be empty")
	}

	// One root per block, and every root is in a different block.
	roots := p.RootElems()
	var viaRoots []string
	for e := range p.Roots() {
		viaRoots = append(viaRoots, e)
	}
	if len(roots) != 2 || !reflect.DeepEqual(roots, viaRoots) || p.Equivalent(roots[0], roots[1]) {
		t.Fatalf("RootElems = %v, Roots = %v", roots, viaRoots)
	}
	for e := range p.Roots() { // stopping early must work
		_ = e
		break
	}
	if r, ok := p.Rep("c"); !ok || !p.Equivalent(r, "c") {
		t.Fatalf("Rep(c) = %q, %v", r, ok)
	}
	if _, ok := p.Rep("x"); ok {
		t.Fatal("Rep of an untracked element must report false")
	}

	// Apply: head once per block, tail(head, x) for all other elements.
	var heads []string
	tails := map[string]string{}
	p.Apply(func(h string) { heads = append(heads, h) }, func(h, x string) { tails[x] = h })
	if len(heads) != 2 || len(tails) != 3 {
		t.Fatalf("Apply: heads=%v tails=%v", heads, tails)
	}
	for x, h := range tails {
		if !p.Equivalent(h, x) || h == x || !slices.Contains(heads, h) {
			t.Fatalf("Apply: tail(%q, %q) is wrong", h, x)
		}
	}
	// Blocks: all elements, once, grouped.
	var all []string
	for _, b := range p.Blocks() {
		all = append(all, b...)
	}
	if !reflect.DeepEqual(sorted(all), []string{"a", "b", "c", "d", "e"}) {
		t.Fatalf("Blocks = %v", p.Blocks())
	}
	// Queries are not steps; refinement is.
	steps := p.Steps()
	p.Refine(nil)
	if p.Steps() != steps+1 {
		t.Fatal("every refinement step counts in Steps")
	}
	steps = p.Steps()
	p.Apply(nil, nil)
	_ = p.Blocks()
	if p.Steps() != steps {
		t.Fatal("queries must not count as steps")
	}
}

func TestSeqEdgeCases(t *testing.T) {
	for _, p := range []*partition.Refinement[int]{partition.NewRefinement[int](nil), partition.NewRefinementInt(0), partition.NewRefinementInt(-3)} {
		if p.Len() != 0 || p.Count() != 0 || p.Refine([]int{1}) || p.RefinePred(func(int, int) bool { return true }) ||
			p.RefineKey(func(int) int { return 1 }) || p.Equivalent(0, 0) || p.Size(0) != 0 || p.Class(0) != -1 {
			t.Fatal("an empty partition must stay empty and answer negatively")
		}
		p.Reset()
		p.Apply(func(int) { t.Fatal("no head for an empty partition") }, nil)
		if len(p.Blocks()) != 0 || len(p.RootElems()) != 0 {
			t.Fatal("an empty partition has no blocks")
		}
	}
	one := partition.NewRefinementInt(1)
	if one.Count() != 1 || one.RefinePred(func(int, int) bool { t.Fatal("no callback for a singleton"); return true }) {
		t.Fatal("a singleton cannot be split")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic for duplicate elements")
		}
	}()
	partition.NewRefinement([]int{1, 2, 2})
}

func TestSeqUntrackedElements(t *testing.T) {
	p := partition.NewRefinementInt(5)
	p.Refine([]int{-1, 5, 100, 2})
	if p.Count() != 2 || p.Equivalent(2, 3) || !p.Equivalent(0, 4) || p.Equivalent(-1, -1) || p.Equivalent(0, 5) {
		t.Fatalf("untracked elements must be ignored (Count=%d)", p.Count())
	}
}

// The constructors take a slice. They keep their own copy: modifying the slice
// afterwards must not change the partition.
func TestNewRefinementCopiesElements(t *testing.T) {
	elems := []int{10, 20, 30, 40}
	seq := partition.NewRefinement(elems)
	par := partition.NewParRefinement(elems)

	elems[0], elems[1] = 99, 98 // the caller reuses its slice

	if got := seq.Elems(); !reflect.DeepEqual(got, []int{10, 20, 30, 40}) {
		t.Fatalf("Refinement shares the caller's slice: Elems() = %v", got)
	}
	if !seq.Equivalent(10, 20) || seq.Equivalent(99, 98) || seq.Size(10) != 4 {
		t.Fatal("Refinement tracks the elements that were passed in, not the modified slice")
	}
	if !par.Equivalent(10, 20) || par.Equivalent(99, 98) || par.Len() != 4 {
		t.Fatal("ParRefinement tracks the elements that were passed in, not the modified slice")
	}
}

// ---------------------------------------------------------------------------
// Allocations and memory reuse
// ---------------------------------------------------------------------------

// The number of allocations of a refinement must not grow with the number of
// blocks or with the number of steps.
func TestSeqAllocationsStayLow(t *testing.T) {
	// chain: n steps and n blocks; the worst case for per-step allocations.
	const nChain = 1000
	chain := chainDFA(nChain)
	chainAllocs := testing.AllocsPerRun(5, func() {
		p := partition.NewRefinementInt(nChain)
		key := func(s int) [2]int { return [2]int{b2i(chain.acc[s]), p.Class(chain.delta[s][0])} }
		for p.RefineKey(key) {
		}
	})

	// random: n blocks, few steps (key), and many steps (representative).
	const nRand = 2000
	d := randomDFA(rand.New(rand.NewSource(5)), nRand, 2, 0.5)
	keyAllocs := testing.AllocsPerRun(5, func() {
		p := partition.NewRefinementInt(nRand)
		key := func(s int) [3]int {
			return [3]int{b2i(d.acc[s]), p.Class(d.delta[s][0]), p.Class(d.delta[s][1])}
		}
		for p.RefineKey(key) {
		}
	})
	predAllocs := testing.AllocsPerRun(5, func() {
		p := partition.NewRefinementInt(nRand)
		pred := dfaPred(d, p) // once: a closure per step would be an allocation per step
		for p.RefinePred(pred) {
		}
	})

	t.Logf("allocations: chain(n=%d)=%.0f  random key(n=%d)=%.0f  random pred(n=%d)=%.0f", nChain, chainAllocs, nRand, keyAllocs, nRand, predAllocs)
	for name, got := range map[string]float64{"chain": chainAllocs, "random key": keyAllocs, "random pred": predAllocs} {
		if limit := float64(nChain) / 10; got > limit {
			t.Errorf("%s: %.0f allocations, limit %.0f", name, got, limit)
		}
	}
}

// Reset keeps the memory of the partition and of the steps: refining again does
// not allocate.
func TestSeqResetReusesMemory(t *testing.T) {
	const n = 500
	d := chainDFA(n)
	p := partition.NewRefinementInt(n)
	key := func(s int) [2]int { return [2]int{b2i(d.acc[s]), p.Class(d.delta[s][0])} }
	cycle := func() {
		p.Reset()
		for p.RefineKey(key) {
		}
	}
	cycle()
	if p.Count() != n {
		t.Fatalf("Count = %d, want %d", p.Count(), n)
	}
	// AllocsPerRun runs cycle once to warm up; after that, everything is reused.
	if got := testing.AllocsPerRun(5, cycle); got > 2 {
		t.Fatalf("a refinement after Reset allocated %.0f times; the memory should be reused", got)
	}
	if p.Count() != n {
		t.Fatalf("Count after the cycles = %d, want %d", p.Count(), n)
	}
}

// Every worker count must be accepted, in particular the values that select the
// sequential path (1), the default (<= 0), and more workers than elements. The
// result must not depend on it. (Small inputs are always evaluated by the
// calling goroutine; TestSeqDFAMinimizationParallelEvaluation covers the
// parallel path.)
func TestSeqWorkerCounts(t *testing.T) {
	rng := rand.New(rand.NewSource(12))
	for _, n := range []int{1, 2, 5, 7, 40, 300} {
		for round := 0; round < 10; round++ {
			seed := rng.Intn(1 << 20)
			pred := func(e, r int) bool { return seqHash(e, r, seed)%3 == 0 }
			key := func(e int) [2]int { return [2]int{seqHash(e, 0, seed) % 3, seqHash(e, 1, seed) % 2} }

			ref := partition.NewRefinementInt(n)
			ref.RefinePred(pred)
			ref.RefineKey(key)
			want := seqCanon(classes(ref, ints(n)))

			for _, workers := range []int{-3, 0, 1, 2, 3, 100, 1000} {
				p := partition.NewRefinementInt(n)
				p.SetWorkers(workers)
				p.RefinePred(pred)
				p.RefineKey(key)
				if got := seqCanon(classes(p, ints(n))); !reflect.DeepEqual(got, want) || p.Count() != ref.Count() {
					t.Fatalf("n=%d workers=%d: partition differs from the sequential result", n, workers)
				}
			}
		}
	}
}
