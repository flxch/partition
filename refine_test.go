package partition_test

import (
    "math/rand"
    "reflect"
    "testing"
    "github.com/flxch/partition"
)


// Tests of the sequential Refinement. They use the helpers of parrefine_test.go
// (dfa, randomDFA, mooreReference, normalize, collectBlocks, ints).

// ---------------------------------------------------------------------------
// A naive reference model: block labels per element index
// ---------------------------------------------------------------------------

type seqModel struct {
    lab  []int
    next int
}

func newSeqModel(n int) *seqModel { return &seqModel{lab: make([]int, n), next: 1} }

// reps maps every label to the lowest element index of its block.
func (m *seqModel) reps() map[int]int {
    r := map[int]int{}
    for i, l := range m.lab {
        if _, ok := r[l]; !ok {
            r[l] = i
        }
    }
    return r
}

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

// ---------------------------------------------------------------------------
// Random operations against the model
// ---------------------------------------------------------------------------

// Random sequences of all operations (sequential and parallel variants, dense
// and generic constructor, Reset) must agree with the model after every step.
// The callbacks verify that the representative is the lowest-index member of
// the block and that the partition does not change while a step is evaluated.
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
            reps := m.reps()

            // check runs inside callbacks.
            check := func(elem, rep int) {
                i, r := pos[elem], pos[rep]
                if r != reps[pre[i]] {
                    t.Errorf("round %d: rep of %d is %d, want the lowest-index member %d", round, elem, rep, elems[reps[pre[i]]])
                }
                j := (i*7 + seed) % n
                if p.Equivalent(elem, elems[j]) != (pre[i] == pre[j]) {
                    t.Errorf("round %d: the partition changed during the step (Equivalent(%d,%d))", round, elem, elems[j])
                }
                if p.Equivalent(elem, rep) != true {
                    t.Errorf("round %d: rep %d is not in the block of %d", round, rep, elem)
                }
            }
            predF := func(e, r int) bool { return seqHash(e, r, seed)%3 == 0 }
            multiF := func(e, r int) int { return seqHash(e, r, seed) % 4 }
            keyF := func(e int) [2]int { return [2]int{seqHash(e, 0, seed) % 3, seqHash(e, 1, seed) % 2} }
            rank := func(k [2]int) int { return k[0]*2 + k[1] }

            var changed, want bool
            kind := rng.Intn(11)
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
                workers := 1 + 2*(kind-1)
                f := func(e, r int) bool { check(e, r); return predF(e, r) }
                if workers == 1 {
                    changed = p.RefinePred(f)
                } else {
                    changed = p.RefinePredPar(f, workers)
                }
                want = m.groupBy(func(i int) int { return b2i(predF(elems[i], elems[reps[pre[i]]])) })
            case 3, 4:
                workers := 1 + 2*(kind-3)
                f := func(e, r int) int { check(e, r); return multiF(e, r) }
                if workers == 1 {
                    changed = p.RefineMulti(f)
                } else {
                    changed = p.RefineMultiPar(f, workers)
                }
                want = m.groupBy(func(i int) int { return multiF(elems[i], elems[reps[pre[i]]]) })
            case 5, 6:
                workers := 1 + 2*(kind-5)
                f := func(e int) [2]int { check(e, elems[reps[pre[pos[e]]]]); return keyF(e) }
                if workers == 1 {
                    changed = p.RefineKey(f)
                } else {
                    changed = p.RefineKeyPar(f, workers)
                }
                want = m.groupBy(func(i int) int { return rank(keyF(elems[i])) })
            case 7: // a block whose elements all get the same key must not split
                c := 1 + rng.Intn(5)
                changed = p.RefineMulti(func(e, r int) int { return c })
                want = false
            case 8:
                changed = p.RefinePred(func(e, r int) bool { return true })
                want = false
            case 9:
                p.Reset()
                m = newSeqModel(n)
                changed, want = false, false
                if p.Count() != 1 || p.Steps() != 0 {
                    t.Fatalf("round %d: Reset left Count=%d Steps=%d", round, p.Count(), p.Steps())
                }
            case 10: // splitter that contains everything: no split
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
        // Apply must report exactly the blocks of the model.
        got := normalize(n, mapBlocks(collectBlocks(p.Apply), pos))
        want := normalize(n, labelBlocks(m.lab))
        if !reflect.DeepEqual(got, want) {
            t.Fatalf("round %d: Apply reports %v, model %v", round, got, want)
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
// Regression tests for defects of the previous implementation
// ---------------------------------------------------------------------------

// A splitter that contains a whole block separates nothing; the previous
// implementation split off the last element of the block.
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

// If every element of a block gets the same key, the block is not split (the
// previous implementation shattered such a block into singletons).
func TestSeqUniformKeysDoNotSplit(t *testing.T) {
    p := partition.NewRefinementInt(6)
    for i := 0; i < 3; i++ {
        if p.RefinePred(func(e, r int) bool { return true }) ||
            p.RefineMulti(func(e, r int) int { return 1 }) ||
            p.RefineKey(func(e int) string { return "same" }) {
            t.Fatal("a uniform key must not split a block")
        }
    }
    if p.Count() != 1 {
        t.Fatalf("Count = %d, want 1", p.Count())
    }
}

// An element that is listed twice in the splitter is moved once (the previous
// implementation split it off a second time).
func TestSeqDuplicatesInSplitter(t *testing.T) {
    p := partition.NewRefinementInt(6)
    p.Refine([]int{1, 2, 1})
    if p.Count() != 2 || !p.Equivalent(1, 2) || p.Equivalent(1, 0) || !p.Equivalent(0, 5) {
        t.Fatalf("Refine([1 2 1]) must give {1,2} and the rest; Count=%d", p.Count())
    }
}

// The representative is the member of the block that comes first in the input,
// also after the element that was the representative has been split off (the
// previous implementation kept comparing with the element that had left).
func TestSeqRepresentativeIsAlwaysAMember(t *testing.T) {
    p := partition.NewRefinement([]int{5, 3, 9, 1, 7})
    reps := map[int]bool{}
    p.RefinePred(func(e, r int) bool { reps[r] = true; return false })
    if !reflect.DeepEqual(reps, map[int]bool{5: true}) {
        t.Fatalf("representatives %v, want only 5", reps)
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
    if !reflect.DeepEqual(reps, map[int]bool{3: true}) {
        t.Fatalf("representatives %v, want only 3", reps)
    }
}

// Reset must release every block once (the previous implementation put blocks
// into the pool once per element, so later splits handed out the same block
// several times).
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
        if p.Count() != 1 || p.Size(0) != n || !p.Equivalent(0, n-1) {
            t.Fatalf("cycle %d: Reset did not restore the trivial partition", cycle)
        }
    }
}

// While a step is evaluated, the partition does not change: callbacks see the
// same number of blocks for every element (the previous implementation split
// blocks while it was still evaluating the callbacks).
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

// ---------------------------------------------------------------------------
// DFA minimization: the motivating use
// ---------------------------------------------------------------------------

func b2u(b bool) uint64 { return uint64(b2i(b)) }

func TestSeqDFAMinimization(t *testing.T) {
    rng := rand.New(rand.NewSource(2025))
    for round := 0; round < 120; round++ {
        n := 2 + rng.Intn(120)
        k := 1 + rng.Intn(3)
        d := randomDFA(rng, n, k, 0.3)
        want := d.mooreReference()
        for _, dense := range []bool{true, false} {
            fresh := func() *partition.Refinement[int] {
                if dense {
                    return partition.NewRefinementInt(n)
                }
                return partition.NewRefinement(ints(n))
            }
            result := func(p *partition.Refinement[int]) []int { return normalize(n, collectBlocks(p.Apply)) }

            for _, workers := range []int{1, 4} {
                // Predicate: s differs from the representative of its block.
                p := fresh()
                pred := func(s, r int) bool {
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
                for p.RefinePredPar(pred, workers) {
                }
                if !reflect.DeepEqual(result(p), want) {
                    t.Fatalf("round %d dense=%v workers=%d: RefinePred differs from Moore", round, dense, workers)
                }

                // Classifier: a partial signature that is 0 for states like the
                // representative; different keys only for states that differ.
                p = fresh()
                classify := func(s, r int) int {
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
                for p.RefineMultiPar(classify, workers) {
                }
                if !reflect.DeepEqual(result(p), want) {
                    t.Fatalf("round %d dense=%v workers=%d: RefineMulti differs from Moore", round, dense, workers)
                }

                // Key: the full signature (Moore's algorithm).
                p = fresh()
                key := func(s int) partition.Key {
                    parts := []uint64{b2u(d.acc[s])}
                    for _, succ := range d.delta[s] {
                        parts = append(parts, uint64(p.Class(succ)))
                    }
                    return partition.MakeKey(parts...)
                }
                steps := 0
                for p.RefineKeyPar(key, workers) {
                    steps++
                }
                if !reflect.DeepEqual(result(p), want) {
                    t.Fatalf("round %d dense=%v workers=%d: RefineKey differs from Moore", round, dense, workers)
                }
            }
        }
    }
}

// The functions that refine until the partition is stable hand the partition
// to the callback, which is what makes DFA minimization possible with them.
func TestSeqTopLevelFunctionsMinimizeDFA(t *testing.T) {
    rng := rand.New(rand.NewSource(77))
    for round := 0; round < 40; round++ {
        n := 2 + rng.Intn(100)
        d := randomDFA(rng, n, 2, 0.4)
        want := d.mooreReference()
        pred := func(p *partition.Refinement[int], s, r int) bool {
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
        classify := func(p *partition.Refinement[int], s, r int) int {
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
        key := func(p *partition.Refinement[int], s int) partition.Key {
            parts := []uint64{b2u(d.acc[s])}
            for _, succ := range d.delta[s] {
                parts = append(parts, uint64(p.Class(succ)))
            }
            return partition.MakeKey(parts...)
        }
        runs := map[string]func(head func(int), tail func(int, int)){
            "RefinePred":     func(h func(int), tl func(int, int)) { partition.RefinePred(h, tl, ints(n), pred) },
            "RefinePredPar":  func(h func(int), tl func(int, int)) { partition.RefinePredPar(h, tl, ints(n), pred, 4) },
            "RefineMulti":    func(h func(int), tl func(int, int)) { partition.RefineMulti(h, tl, ints(n), classify) },
            "RefineMultiPar": func(h func(int), tl func(int, int)) { partition.RefineMultiPar(h, tl, ints(n), classify, 4) },
            "RefineKey":      func(h func(int), tl func(int, int)) { partition.RefineKey(h, tl, ints(n), key) },
            "RefineKeyPar":   func(h func(int), tl func(int, int)) { partition.RefineKeyPar(h, tl, ints(n), key, 4) },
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
    if got := normalize(8, blocks); !reflect.DeepEqual(got, []int{0, 0, 2, 2, 4, 4, 6, 6}) {
        t.Fatalf("Refine: %v", got)
    }
    called := false
    mark := func(int) { called = true }
    partition.Refine(mark, nil, nil, []int{1})
    partition.RefinePred(mark, nil, nil, func(*partition.Refinement[int], int, int) bool { return true })
    partition.RefineMulti(mark, nil, nil, func(*partition.Refinement[int], int, int) int { return 1 })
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
    for x := 0; x < 6; x++ {
        for y := 0; y < 6; y++ {
            if (p.Class(x) == p.Class(y)) != p.Equivalent(x, y) {
                t.Fatalf("Class and Equivalent disagree on %d,%d", x, y)
            }
        }
    }
    if p.Class(-1) != -1 || p.Class(6) != -1 {
        t.Fatal("untracked elements have class -1")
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
    if got := p.BlockElems("d"); !reflect.DeepEqual(got, []string{"b", "d"}) {
        t.Fatalf("BlockElems(d) = %v", got)
    }
    if p.BlockElems("x") != nil {
        t.Fatal("BlockElems of an untracked element must be nil")
    }
    var viaIter []string
    for e := range p.Block("c") {
        viaIter = append(viaIter, e)
    }
    if !reflect.DeepEqual(viaIter, []string{"a", "c", "e"}) {
        t.Fatalf("Block(c) = %v", viaIter)
    }
    var roots []string
    for e := range p.Roots() {
        roots = append(roots, e)
    }
    if !reflect.DeepEqual(roots, []string{"a", "b"}) || !reflect.DeepEqual(p.RootElems(), []string{"a", "b"}) {
        t.Fatalf("Roots = %v RootElems = %v", roots, p.RootElems())
    }
    var heads []string
    tails := map[string]string{}
    p.Apply(func(h string) { heads = append(heads, h) }, func(h, x string) { tails[x] = h })
    if !reflect.DeepEqual(heads, []string{"a", "b"}) || !reflect.DeepEqual(tails, map[string]string{"c": "a", "e": "a", "d": "b"}) {
        t.Fatalf("Apply: heads=%v tails=%v", heads, tails)
    }
    steps := p.Steps()
    p.Refine(nil)
    if p.Steps() != steps+1 {
        t.Fatal("every refinement step counts in Steps")
    }
}

func TestSeqEdgeCases(t *testing.T) {
    for _, p := range []*partition.Refinement[int]{partition.NewRefinement[int](nil), partition.NewRefinementInt(0), partition.NewRefinementInt(-3)} {
        if p.Len() != 0 || p.Count() != 0 || p.Refine([]int{1}) || p.RefinePred(func(int, int) bool { return true }) ||
            p.RefineMulti(func(int, int) int { return 1 }) || p.RefineKey(func(int) int { return 1 }) ||
            p.Equivalent(0, 0) || p.Size(0) != 0 || p.Class(0) != -1 {
            t.Fatal("an empty partition must stay empty and answer negatively")
        }
        p.Reset()
        p.Apply(func(int) { t.Fatal("no head for an empty partition") }, nil)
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

// ---------------------------------------------------------------------------
// Benchmarks
// ---------------------------------------------------------------------------

// RefineKey needs few steps (Moore); RefinePred splits one group per block and
// step and may need many more steps, each of which costs O(n). The sizes differ
// so that both finish quickly; compare the numbers per step, not per run.
func BenchmarkSeqMinimize(b *testing.B) {
    rng := rand.New(rand.NewSource(1))
    big := randomDFA(rng, 100000, 2, 0.5)
    small := randomDFA(rng, 3000, 2, 0.5)
    b.Run("RefineKey/n=100000", func(b *testing.B) {
        d, n := big, 100000
        b.ReportAllocs()
        for i := 0; i < b.N; i++ {
            p := partition.NewRefinementInt(n)
            key := func(s int) [3]int {
                return [3]int{b2i(d.acc[s]), p.Class(d.delta[s][0]), p.Class(d.delta[s][1])}
            }
            steps := 0
            for p.RefineKey(key) {
                steps++
            }
            b.ReportMetric(float64(steps), "steps")
        }
    })
    for _, c := range []string{"RefineKey", "RefinePred"} {
        b.Run(c+"/n=3000", func(b *testing.B) {
            d, n := small, 3000
            b.ReportAllocs()
            for i := 0; i < b.N; i++ {
                p := partition.NewRefinementInt(n)
                steps := 0
                if c == "RefineKey" {
                    key := func(s int) [3]int {
                        return [3]int{b2i(d.acc[s]), p.Class(d.delta[s][0]), p.Class(d.delta[s][1])}
                    }
                    for p.RefineKey(key) {
                        steps++
                    }
                } else {
                    pred := func(s, r int) bool {
                        return d.acc[s] != d.acc[r] || !p.Equivalent(d.delta[s][0], d.delta[r][0]) || !p.Equivalent(d.delta[s][1], d.delta[r][1])
                    }
                    for p.RefinePred(pred) {
                        steps++
                    }
                }
                b.ReportMetric(float64(steps), "steps")
            }
        })
    }
}
