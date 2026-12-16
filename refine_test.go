package partition_test

import (
    "slices"
    "testing"

    "github.com/flxch/partition"
)

// equal returns true when the slices s and t contain the same
// elements. Duplicates are irrelevant.
func equal[T comparable](s, t []T) bool {
    // Is s a "subset" of t?
    for _, v := range s {
        if !slices.Contains(t, v) {
            return false
        }
    }
    // Is t a "subset" of s?
    for _, v := range t {
        if !slices.Contains(s, v) {
            return false
        }
    }
    return true
}


func TestRefineInts(t *testing.T) {
    elems := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
    splitters := [][]int{
        {0, 3, 5},
        {3, 4, 6, 7},
        {3, 4, 6, 7},
        {2, 3, 5, 8},
    }

    blocks := make([][]int, len(elems))
    partition.Refine(func(a int) { blocks[a] = []int{a} }, func(a, b int) { blocks[a] = append(blocks[a], b) },
        elems, splitters...)
    t.Logf("blocks: %v", blocks)

    // Check.
    expected := [][]int{
        {0},
        {1, 9},
        {2, 8},
        {3},
        {4, 6, 7},
        {5},
    }
    for _, b := range blocks {
        if len(b) > 0 {
            if v := slices.Min(b); !equal(b, expected[v]) {
                t.Errorf("nonmatching blocks %v and %v", b, expected[v])
            }
        }
    }
}

func TestRefinementInt(t *testing.T) {
    n := 10
    p := partition.NewRefinementInt(n)
    if p.Len() != n {
        t.Errorf("expected Len %d, got %d", n, p.Len())
    }
    if p.Count() != 1 {
        t.Errorf("expected initial number of blocks 1, got %d", p.Count())
    }

    p.Refine([]int{0, 3, 5})
    if p.Size(0) != 3 || p.Size(1) != 7 {
        t.Errorf("unexpected sizes after refinement")
    }
    if p.Count() != 2 {
        t.Errorf("expected number of blocks 2, got %d", p.Count())
    }

    if p.Equivalent(0, 1) {
        t.Errorf("0 and 1 should not be equivalent")
    }
    if !p.Equivalent(0, 5) {
        t.Errorf("0 and 5 should be equivalent")
    }

    // Test Iterators
    repsCount := 0
    for range p.Roots() {
        repsCount++
    }
    if repsCount != p.Count() {
        t.Errorf("expected %d representatives, got %d", p.Count(), repsCount)
    }

    elemCount := 0
    for range p.Block(0) {
        elemCount++
    }
    if elemCount != p.Size(0) {
        t.Errorf("expected %d elements in block, got %d", p.Size(0), elemCount)
    }

    nonExistentCount := 0
    for range p.Block(99) {
        nonExistentCount++
    }
    if nonExistentCount != 0 {
        t.Errorf("expected 0 elements for non-tracked element")
    }

    // Test BlockElems early termination (break out of range loop)
    terminatedCount := 0
    for range p.Block(0) {
        terminatedCount++
        break
    }
    if terminatedCount != 1 {
        t.Errorf("expected early termination to yield 1 element, got %d", terminatedCount)
    }

    // Test singleton/non-refined element block elements iterator
    singletonCount := 0
    for range p.Block(1) {
        singletonCount++
    }
    if singletonCount != 7 {
        t.Errorf("expected 7 elements for block containing 1, got %d", singletonCount)
    }
}

func TestRefineStrings(t *testing.T) {
    elems := []string{"apple", "banana", "cherry", "date", "elderberry", "fig", "grape"}
    splitters := [][]string{
        {"banana", "date"},
        {"apple", "fig", "grape"},
    }

    blocks := make(map[string][]string, len(elems))
    partition.Refine(func(a string) { blocks[a] = []string{a} }, func(a, b string) { blocks[a] = append(blocks[a], b) },
        elems, splitters...)
    t.Logf("blocks: %v", blocks)

    // Check.
    expected := map[string][]string{
        "apple":  []string{"apple", "fig", "grape"},
        "banana": []string{"banana", "date"},
        "cherry": []string{"cherry", "elderberry"},
    }
    for _, b := range blocks {
        if len(b) > 0 {
            if v := slices.Min(b); !equal(b, expected[v]) {
                t.Errorf("nonmatching blocks %v and %v", b, expected[v])
            }
        }
    }
}


func TestRefineFuncPar_Ints(t *testing.T) {
    elems := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
    split := func(step int, v int) bool {
        switch step {
        case 0:
            return v%2 == 0 // evens
        case 1:
            return v < 5
        default:
            return false
        }
    }

    // Reference sequential result
    wantBlocks := make([][]int, len(elems))
    partition.RefineFunc(func(a int) { wantBlocks[a] = []int{a} }, func(a, b int) { wantBlocks[a] = append(wantBlocks[a], b) }, elems, split)

    for _, workers := range []int{1, 2, 4} {
        gotBlocks := make([][]int, len(elems))
        partition.RefineFuncPar(func(a int) { gotBlocks[a] = []int{a} }, func(a, b int) { gotBlocks[a] = append(gotBlocks[a], b) }, elems, split, workers)
        for i, b := range gotBlocks {
            if len(b) > 0 {
                if !equal(b, wantBlocks[i]) {
                    t.Errorf("workers=%d: block mismatch at %d: got %v, want %v", workers, i, b, wantBlocks[i])
                }
            }
        }
    }
}

func TestRefineFuncPar_Strings(t *testing.T) {
    elems := []string{"apple", "banana", "cherry", "date", "elderberry", "fig", "grape"}
    split := func(step int, s string) bool {
        return len(s) > 5 && step == 0
    }

    wantBlocks := make(map[string][]string)
    partition.RefineFunc(func(a string) { wantBlocks[a] = []string{a} }, func(a, b string) { wantBlocks[a] = append(wantBlocks[a], b) }, elems, split)

    for _, workers := range []int{1, 3} {
        gotBlocks := make(map[string][]string)
        partition.RefineFuncPar(func(a string) { gotBlocks[a] = []string{a} }, func(a, b string) { gotBlocks[a] = append(gotBlocks[a], b) }, elems, split, workers)
        for k, b := range gotBlocks {
            if len(b) > 0 {
                if !equal(b, wantBlocks[k]) {
                    t.Errorf("workers=%d: block mismatch for %q: got %v, want %v", workers, k, b, wantBlocks[k])
                }
            }
        }
    }
}

func TestRefinement_RefineFuncPar_Method(t *testing.T) {
    elems := []int{1, 2, 3, 4, 5, 6}
    split := func(step int, v int) bool { return v%2 == 0 }
    p := partition.NewRefinement(elems...)
    changed := p.RefineFuncPar(split, 2)
    if !changed {
        t.Errorf("expected change in partition")
    }
    // Now check that the blocks are as expected (evens vs odds)
    evens := []int{}
    odds := []int{}
    for _, v := range elems {
        if p.Size(v) > 1 {
            if v%2 == 0 {
                evens = append(evens, v)
            } else {
                odds = append(odds, v)
            }
        }
    }
    if len(evens) == 0 || len(odds) == 0 {
        t.Errorf("expected both even and odd blocks, got evens=%v odds=%v", evens, odds)
    }
}


