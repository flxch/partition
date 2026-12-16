package partition_test

import (
    "reflect"
    "slices"
    "sort"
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


func formatGroup[T comparable](g []T) string {
    cp := append([]T(nil), g...)
    sort.Slice(cp, func(i, j int) bool {
        return toSortableKey(cp[i]) < toSortableKey(cp[j])
    })
    parts := make([]string, len(cp))
    for i, v := range cp {
        parts[i] = toSortableKey(v)
    }
    return "[" + joinComma(parts) + "]"
}

func toSortableKey[T comparable](v T) string {
    switch x := any(v).(type) {
    case int:
        return padInt(x)
    case string:
        return x
    default:
        return reflect.ValueOf(v).String()
    }
}

func padInt(x int) string {
    // Lexicographically ordered representation for signed ints.
    u := uint64(int64(x)) ^ (1 << 63)
    var buf [20]byte
    for i := 19; i >= 0; i-- {
        buf[i] = byte('0' + u%10)
        u /= 10
    }
    return string(buf[:])
}

func joinComma(s []string) string {
    if len(s) == 0 {
        return ""
    }
    out := s[0]
    for i := 1; i < len(s); i++ {
        out += "," + s[i]
    }
    return out
}

func partitionSnapshot[T comparable](p *partition.Refinement[T]) []string {
    elems := p.Elems()
    if len(elems) == 0 {
        return nil
    }

    seen := make(map[T]bool, len(elems))
    var groups []string
    for _, v := range elems {
        if seen[v] {
            continue
        }
        var blk []T
        for x := range p.Block(v) {
            blk = append(blk, x)
            seen[x] = true
        }
        groups = append(groups, formatGroup(blk))
    }
    sort.Strings(groups)
    return groups
}

func TestEmptyAndSingletons(t *testing.T) {
    headCalls := 0
    tailCalls := 0
    partition.Refine[int](
        func(int) { headCalls++ },
        func(int, int) { tailCalls++ },
        nil,
        []int{1, 2},
    )
    if headCalls != 0 || tailCalls != 0 {
        t.Fatalf("expected 0 callbacks for empty input, got head=%d tail=%d", headCalls, tailCalls)
    }

    partition.Refine[int](
        func(int) { headCalls++ },
        func(int, int) { tailCalls++ },
        []int{42},
    )
    if headCalls != 1 || tailCalls != 0 {
        t.Fatalf("expected 1 head and 0 tail for single element, got head=%d tail=%d", headCalls, tailCalls)
    }
}

func TestRefinePredRepresentativeAndFixpoint(t *testing.T) {
    // Split elements whose parity differs from their block representative.
    p := partition.NewRefinement(1, 2, 3, 4, 5, 6)
    if p.Count() != 1 {
        t.Fatalf("expected initial block count 1, got %d", p.Count())
    }

    changed := p.RefinePred(func(elem, rep int) bool {
        return (elem % 2) != (rep % 2)
    })
    if !changed {
        t.Fatal("expected first RefinePred step to split")
    }
    if p.Count() != 2 {
        t.Fatalf("expected 2 blocks after parity split, got %d", p.Count())
    }
    if !p.Equivalent(1, 3) || !p.Equivalent(3, 5) {
        t.Fatal("expected odd numbers to remain in the same block")
    }
    if !p.Equivalent(2, 4) || !p.Equivalent(4, 6) {
        t.Fatal("expected even numbers to remain in the same block")
    }
    if p.Equivalent(1, 2) {
        t.Fatal("expected odd and even numbers to be separated")
    }

    // Second pass with same predicate should make no changes.
    if p.RefinePred(func(elem, rep int) bool {
        return (elem % 2) != (rep % 2)
    }) {
        t.Fatal("expected second RefinePred pass to report no changes")
    }
}

func TestRefineMultiBucketsAndReset(t *testing.T) {
    p := partition.NewRefinement(0, 1, 2, 3, 4, 5, 6, 7, 8)
    // Classify into 3 buckets based on (elem - rep) mod 3.
    changed := p.RefineMulti(func(elem, rep int) int {
        diff := (elem - rep) % 3
        if diff < 0 {
            diff += 3
        }
        return diff
    })
    if !changed {
        t.Fatal("expected RefineMulti to split block")
    }
    if p.Count() != 3 {
        t.Fatalf("expected 3 blocks, got %d", p.Count())
    }
    if !p.Equivalent(0, 3) || !p.Equivalent(3, 6) {
        t.Fatal("expected 0, 3, 6 to share a block")
    }
    if !p.Equivalent(1, 4) || !p.Equivalent(4, 7) {
        t.Fatal("expected 1, 4, 7 to share a block")
    }
    if !p.Equivalent(2, 5) || !p.Equivalent(5, 8) {
        t.Fatal("expected 2, 5, 8 to share a block")
    }

    // Reset should restore a single block of size 9.
    p.Reset()
    if p.Count() != 1 {
        t.Fatalf("expected 1 block after Reset, got %d", p.Count())
    }
    if p.Size(4) != 9 {
        t.Fatalf("expected block size 9 after Reset, got %d", p.Size(4))
    }
    if !p.Equivalent(0, 8) {
        t.Fatal("expected all elements to be equivalent after Reset")
    }
}

func TestParallelMatchesSequential(t *testing.T) {
    elems := make([]int, 256)
    for i := range elems {
        elems[i] = i
    }

    seqPred := partition.NewRefinement(elems...)
    for seqPred.RefinePred(func(elem, rep int) bool {
        return (elem/16) != (rep/16) && elem%2 == 1
    }) {
    }

    parPred := partition.NewRefinement(elems...)
    for parPred.RefinePredPar(func(elem, rep int) bool {
        return (elem/16) != (rep/16) && elem%2 == 1
    }, 4) {
    }

    if !reflect.DeepEqual(partitionSnapshot(seqPred), partitionSnapshot(parPred)) {
        t.Fatalf("RefinePredPar diverged from RefinePred:\nseq=%v\npar=%v",
            partitionSnapshot(seqPred), partitionSnapshot(parPred))
    }

    seqMulti := partition.NewRefinement(elems...)
    for seqMulti.RefineMulti(func(elem, rep int) int {
        return (elem % 5) - (rep % 5)
    }) {
    }

    parMulti := partition.NewRefinement(elems...)
    for parMulti.RefineMultiPar(func(elem, rep int) int {
        return (elem % 5) - (rep % 5)
    }, 4) {
    }

    if !reflect.DeepEqual(partitionSnapshot(seqMulti), partitionSnapshot(parMulti)) {
        t.Fatalf("RefineMultiPar diverged from RefineMulti:\nseq=%v\npar=%v",
            partitionSnapshot(seqMulti), partitionSnapshot(parMulti))
    }
}

func TestIteratorsAndQueries(t *testing.T) {
    p := partition.NewRefinementInt(6)
    p.RefineMulti(func(elem, rep int) int {
        return elem % 2
    })

    var roots []int
    for r := range p.Roots() {
        roots = append(roots, r)
    }
    if len(roots) != 2 {
        t.Fatalf("expected 2 roots, got %v", roots)
    }

    var evenBlock []int
    for x := range p.Block(0) {
        evenBlock = append(evenBlock, x)
    }
    sort.Ints(evenBlock)
    if !reflect.DeepEqual(evenBlock, []int{0, 2, 4}) {
        t.Fatalf("expected block [0 2 4], got %v", evenBlock)
    }

    gotElems := p.BlockElems(3)
    sort.Ints(gotElems)
    if !reflect.DeepEqual(gotElems, []int{1, 3, 5}) {
        t.Fatalf("expected BlockElems(3) = [1 3 5], got %v", gotElems)
    }

    if p.Size(999) != 0 {
        t.Fatalf("expected Size(999) = 0, got %d", p.Size(999))
    }
    if p.Equivalent(0, 999) {
        t.Fatal("expected Equivalent with untracked element to be false")
    }
}

func FuzzRefinePredAndMulti(f *testing.F) {
    f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8}, uint8(3))
    f.Add([]byte{}, uint8(2))
    f.Add([]byte{10, 10, 10}, uint8(5))

    f.Fuzz(func(t *testing.T, data []byte, mod uint8) {
        if mod == 0 {
            mod = 1
        }
        elems := make([]int, len(data))
        for i, b := range data {
            elems[i] = int(b)
        }

        pMulti := partition.NewRefinement(elems...)
        for steps := 0; steps < 32; steps++ {
            if !pMulti.RefineMulti(func(elem, rep int) int {
                return (elem % int(mod)) - (rep % int(mod))
            }) {
                break
            }
        }

        var total int
        var sumSq int
        seenRoot := make(map[int]bool)
        for _, v := range elems {
            sz := pMulti.Size(v)
            if sz <= 0 {
                t.Fatalf("tracked element %d has invalid block size %d", v, sz)
            }
            total += sz

            var root int
            for r := range pMulti.Block(v) {
                root = r
                break
            }
            if !seenRoot[root] {
                seenRoot[root] = true
                sumSq += sz * sz
            }
        }
        if len(elems) > 0 && total != sumSq {
            t.Fatalf("sum of Size(v)=%d != sum |B|^2=%d", total, sumSq)
        }
    })
}
