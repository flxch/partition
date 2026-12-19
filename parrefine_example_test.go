package partition_test

import (
    "fmt"
    "slices"

    "github.com/flxch/partition"
)

// sortedBlocks returns the blocks with sorted contents, ordered by their
// smallest element, so that the example output is deterministic.
func sortedBlocks(blocks [][]int) [][]int {
    for _, b := range blocks {
        slices.Sort(b)
    }
    slices.SortFunc(blocks, func(a, b []int) int { return a[0] - b[0] })
    return blocks
}

// Minimize a DFA: states 0..3 form a cycle 0 -> 1 -> 2 -> 3 -> 0 over a single
// letter, and states 0 and 2 are accepting. Opposite states behave the same,
// so the minimal automaton has two states: {0, 2} and {1, 3}.
func ExampleRefineFuncAsync() {
    delta := []int{1, 2, 3, 0} // delta[s] is the successor of s
    accepting := []bool{true, false, true, false}

    // split reports whether s differs from the block's representative. The
    // View enforces the iteration rule: Equivalent only consults blocks that
    // are at least as refined as the block under evaluation.
    split := func(v *partition.View[int], s int) bool {
        r := v.Rep()
        if accepting[s] != accepting[r] {
            return true
        }
        return !v.Equivalent(delta[s], delta[r])
    }

    var blocks [][]int
    index := map[int]int{} // head element -> position in blocks
    head := func(h int) {
        index[h] = len(blocks)
        blocks = append(blocks, []int{h})
    }
    tail := func(h, x int) {
        blocks[index[h]] = append(blocks[index[h]], x)
    }

    // Four workers and the default queue (heap, lowest level first).
    partition.RefineFuncAsync(head, tail, []int{0, 1, 2, 3}, split, 4, nil)

    fmt.Println(sortedBlocks(blocks))
    // Output: [[0 2] [1 3]]
}

// Minimize the same DFA by signatures (Moore refinement). The key of a state is
// its acceptance flag plus the classes of its successors in the current
// partition; a block is split into one block per distinct key, so the number
// of rounds is not driven by the number of different signatures in a block.
func ExampleRefineKeyAsync() {
    delta := []int{1, 2, 3, 0}
    accepting := []bool{true, false, true, false}

    key := func(v *partition.View[int], s int) partition.Key {
        acc := uint64(0)
        if accepting[s] {
            acc = 1
        }
        c, ok := v.Class(delta[s]) // class of the successor in the current partition
        if !ok {
            return "" // not known yet: the view is stale, the task is retried
        }
        return partition.MakeKey(acc, uint64(c))
    }

    var blocks [][]int
    index := map[int]int{}
    head := func(h int) {
        index[h] = len(blocks)
        blocks = append(blocks, []int{h})
    }
    tail := func(h, x int) { blocks[index[h]] = append(blocks[index[h]], x) }

    partition.RefineKeyAsync(head, tail, []int{0, 1, 2, 3}, key, 4, nil)

    fmt.Println(sortedBlocks(blocks))
    // Output: [[0 2] [1 3]]
}

// Use ParRefinement directly to query the result, and choose the task queue.
func ExampleParRefinement_RefineFunc() {
    p := partition.NewParRefinement([]int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})

    // Split the numbers by their residue modulo 3.
    p.RefineFunc(func(v *partition.View[int], x int) bool {
        return x%3 != v.Rep()%3
    }, 2, partition.NewFIFOQueue())

    fmt.Println("blocks:", p.Count())
    fmt.Println("0 ~ 6:", p.Equivalent(0, 6))
    fmt.Println("0 ~ 1:", p.Equivalent(0, 1))
    fmt.Println(sortedBlocks(p.Blocks()))
    // Output:
    // blocks: 3
    // 0 ~ 6: true
    // 0 ~ 1: false
    // [[0 3 6 9] [1 4 7] [2 5 8]]
}

// RefineKey splits a block into one block per distinct key. The key type is
// inferred from the key function (generic methods need Go 1.27). Here the key
// does not depend on the view, so the root block splits into all three blocks
// at once: one task for the root plus one clean check per new block.
func ExampleParRefinement_RefineKey() {
    p := partition.NewParRefinement([]int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})

    p.RefineKey(func(_ *partition.View[int], x int) int { return x % 3 }, 2, nil)

    fmt.Println("blocks:", p.Count())
    fmt.Println("tasks:", p.Evaluations())
    fmt.Println(sortedBlocks(p.Blocks()))
    // Output:
    // blocks: 3
    // tasks: 4
    // [[0 3 6 9] [1 4 7] [2 5 8]]
}

// If the elements are the integers 0, ..., n-1, use the Int variants: they need
// no slice of elements and no map from elements to indices.
func ExampleRefineKeyAsyncInt() {
    delta := []int{1, 2, 3, 0}
    accepting := []bool{true, false, true, false}

    key := func(v *partition.View[int], s int) partition.Key {
        acc := uint64(0)
        if accepting[s] {
            acc = 1
        }
        c, ok := v.Class(delta[s])
        if !ok {
            return ""
        }
        return partition.MakeKey(acc, uint64(c))
    }

    var blocks [][]int
    index := map[int]int{}
    head := func(h int) {
        index[h] = len(blocks)
        blocks = append(blocks, []int{h})
    }
    tail := func(h, x int) { blocks[index[h]] = append(blocks[index[h]], x) }

    // n = 4: the states are 0, 1, 2, 3.
    partition.RefineKeyAsyncInt(head, tail, 4, key, 4, nil)

    fmt.Println(sortedBlocks(blocks))
    // Output: [[0 2] [1 3]]
}

// NewParRefinementInt is the fast constructor for the elements 0, ..., n-1.
// Integers outside this range are untracked.
func ExampleNewParRefinementInt() {
    p := partition.NewParRefinementInt(10)
    p.RefineKey(func(_ *partition.View[int], x int) int { return x % 3 }, 2, nil)

    fmt.Println("blocks:", p.Count())
    fmt.Println("1 ~ 7:", p.Equivalent(1, 7))
    fmt.Println("1 ~ 10:", p.Equivalent(1, 10)) // 10 is not tracked
    fmt.Println(sortedBlocks(p.Blocks()))
    // Output:
    // blocks: 3
    // 1 ~ 7: true
    // 1 ~ 10: false
    // [[0 3 6 9] [1 4 7] [2 5 8]]
}
