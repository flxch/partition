package partition_test

import (
    "fmt"
    //"maps"
    "slices"
    "sort"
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

/*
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


func ExampleRefine() {
    elems := []int{0, 1, 2, 3, 4, 5}
    splitters := [][]int{
        {0, 2, 4}, // First refinement: split out 0, 2, 4
        {1, 4},    // Second refinement: split out 1, 4
    }

    // Refine set of elements, starting from the trivial partition consisting of
    // a single block.  Write the blocks of the resulting partition blocks to
    // the slice blocks.
    blocks := make([][]int, len(elems))
    partition.Refine(func(a int) { blocks[a] = []int{a} }, func(a, b int) { blocks[a] = append(blocks[a], b) },
        elems, splitters...)
    // Note that there is no guarantee how the elements in a block are ordered
    // and at what index a block appears in the slice blocks.

    // Make the smallest element of a block the index of the block.
    for i, b := range blocks {
        if len(b) > 0 {
            blocks[i] = nil
            blocks[slices.Min(b)] = b
        }
    }
    // Print blocks sorted in the order of their smallest element.
    for _, b := range blocks {
        if len(b) > 0 {
            slices.Sort(b)
            fmt.Println(b)
        }
    }

    // Output:
    // [0 2]
    // [1]
    // [3 5]
    // [4]
}

func ExampleRefineFunc() {
    elems := []string{"banana", "apple", "tomato", "broccoli", "cucumber", "kiwi", "potato", "cherry", "orange", "icecream"}
    likedByMinions := []string{"banana", "apple", "papaya", "icecream"}
    isFruit := []string{"apple", "banana", "kiwi", "cherry", "orange"}

    // Refine set of elements, starting from the trivial partition consisting of
    // a single block.  Write the blocks of the resulting partition blocks to
    // the slice map at the end.
    blocks := make(map[string][]string, len(elems))
    partition.RefineFunc(func(a string) { blocks[a] = []string{a} }, func(a, b string) { blocks[a] = append(blocks[a], b) },
        elems,
        func(i int, s string) bool {
            return i == 1 && slices.Contains(likedByMinions, s) || i == 2 && slices.Contains(isFruit, s)
        })
    // Note that there is no guarantee how the elements in a slice are ordered
    // and at under which key a block appears in the map.

    // Make the smallest element of a block the key of the block.
    for k, b := range blocks {
        delete(blocks, k)
        slices.Sort(b)
        blocks[b[0]] = b
    }
    // Print blocks sorted in the order of blocks' smallest element.
    for _, v := range slices.Sorted(maps.Keys(blocks)) {
        fmt.Println(blocks[v])
    }

    // Output:
    // [apple banana]
    // [broccoli cucumber potato tomato]
    // [cherry kiwi orange]
    // [icecream]
}

func ExampleRefinement() {
    // Create a Refinement instance for integers 0..5 using NewRefinementInt.
    p := partition.NewRefinementInt(6)

    // Refine the partition with some splitters.
    p.Refine([]int{0, 2, 4})
    p.Refine([]int{1, 4})

    fmt.Println("Number of blocks:", p.Count())

    // Iterate over block root and block elements using the iterators
    // for the Refinement type.
    var blocks [][]int
    for r := range p.Roots() {
        k := len(blocks)
        blocks = append(blocks, []int{})
        for elem := range p.Block(r) {
            // The first element of a block should be the smallest block
            // element.
            if len(blocks[k]) > 0 && elem < blocks[k][0] {
                blocks[k] = append(blocks[k], blocks[k][0])
                blocks[k][0] = elem
            } else {
                blocks[k] = append(blocks[k], elem)
            }
        }
    }

    // Print blocks.
    for _, block := range blocks {
        // The elements in the block might not be sorted.
        slices.Sort(block)
        fmt.Printf("Block %d: %v\n", block[0], block)
    }

    // Output:
    // Number of blocks: 4
    // Block 0: [0 2]
    // Block 1: [1]
    // Block 3: [3 5]
    // Block 4: [4]
}
*/

func ExampleNewUnionFindInt() {
    // The union-find implementation is optimized for a prefix of the integers.
    // Create a union-find for integers 0..5.
    uf := partition.NewUnionFindInt(6)

    // Merge some blocks.
    uf.Union(0, 1)
    uf.Union(2, 3)
    uf.Union(1, 2)
    uf.Union(4, 5)

    blocks := uf.Blocks()
    // To obtain a canonical presentation, sort each block and order the blocks
    // afterwards after their first elements.
    for _, b := range blocks {
        slices.Sort(b)
    }
    sort.Slice(blocks, func(i, j int) bool { return blocks[i][0] < blocks[j][0] })
    for _, b := range blocks {
        fmt.Println(b)
    }

    // Output:
    // [0 1 2 3]
    // [4 5]
}

func ExampleUnionFind() {
    // Create a union-find for strings.
    uf := partition.NewUnionFind("banana", "apple", "tomato", "papaya", "icecream")

    // Merge some blocks.
    uf.Union("banana", "apple")
    uf.Union("papaya", "icecream")
    uf.Union("apple", "papaya")

    fmt.Println("Number of blocks:", uf.Count())
    _, s := uf.Find("apple")
    fmt.Println("Size of the block that contains apple:", s)
    fmt.Println("Are banana and papaya in the same block?", uf.Equivalent("banana", "papaya"))

    fmt.Println("Block root elements:", uf.RootElems())
    fmt.Println("Blocks:")
    blocks := uf.Blocks()
    // To obtain a canonical presentation, sort each block and order the blocks
    // afterwards after their first elements.
    for _, b := range blocks {
        slices.Sort(b)
    }
    sort.Slice(blocks, func(i, j int) bool { return blocks[i][0] < blocks[j][0] })
    for _, b := range blocks {
        fmt.Println(b)
    }

    // Output:
    // Number of blocks: 2
    // Size of the block that contains apple: 4
    // Are banana and papaya in the same block? true
    // Block root elements: [banana tomato]
    // Blocks:
    // [apple banana icecream papaya]
    // [tomato]
}
