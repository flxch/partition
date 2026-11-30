package partition_test

import (
    "testing"
    "slices"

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

func TestRefinementInts(t *testing.T) {
    n := 10
    p := partition.NewRefinementInts(n)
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
    for range p.RepresentativeElems() {
        repsCount++
    }
    if repsCount != p.Count() {
        t.Errorf("expected %d representatives, got %d", p.Count(), repsCount)
    }

    elemCount := 0
    for range p.BlockElems(0) {
        elemCount++
    }
    if elemCount != p.Size(0) {
        t.Errorf("expected %d elements in block, got %d", p.Size(0), elemCount)
    }

    nonExistentCount := 0
    for range p.BlockElems(99) {
        nonExistentCount++
    }
    if nonExistentCount != 0 {
        t.Errorf("expected 0 elements for non-tracked element")
    }

    // Test BlockElems early termination (break out of range loop)
    terminatedCount := 0
    for range p.BlockElems(0) {
        terminatedCount++
        break
    }
    if terminatedCount != 1 {
        t.Errorf("expected early termination to yield 1 element, got %d", terminatedCount)
    }

    // Test singleton/non-refined element block elements iterator
    singletonCount := 0
    for range p.BlockElems(1) {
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
        "apple" : []string{"apple", "fig", "grape"},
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
