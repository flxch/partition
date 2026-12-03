package partition_test

import (
    "fmt"
    "maps"
    "slices"
    "sort"

    "github.com/flxch/partition"
)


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
    partition.Refine(func(a int) { blocks[a] = []int{a}}, func(a, b int) { blocks[a] = append(blocks[a], b) },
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
    likedByMinions := func(s string) bool { return s == "banana" || s == "apple" || s == "papaya" || s == "icecream" }
    isFruit := func(s string) bool { return s == "apple" || s == "banana" || s == "kiwi" || s == "cherry" || s == "orange" }

    // Refine set of elements, starting from the trivial partition consisting of
    // a single block.  Write the blocks of the resulting partition blocks to
    // the slice map at the end.
    blocks := make(map[string][]string, len(elems))
    partition.RefineFunc(func(a string) { blocks[a] = []string{a}}, func(a, b string) { blocks[a] = append(blocks[a], b) },
        elems,
        likedByMinions, isFruit)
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


func ExampleEulerTourTree() {
    // ExampleEulerTourTree demonstrates usage.
    ett := partition.NewEulerTourTree[string](func(a, b string) bool { return a < b })
    ett.Add("A")
    ett.Add("B")
    ett.Add("C")
    ett.Add("D")

    ett.Link("A", "B")
    ett.Link("B", "C")
    ett.Link("C", "D")

    fmt.Println("A equivalent to D?", ett.Equivalent("A", "D")) // true

    root, _ := ett.Root("D")
    fmt.Println("Root of D:", root) // Should be "A" (or the first added node in the component)

    ett.Cut("B", "C")
    fmt.Println("A equivalent to D after cut?", ett.Equivalent("A", "D")) // false

    root, _ = ett.Root("D")
    fmt.Println("Root of D after cut:", root) // Should be "C" or "D"

    // Output:
    // A equivalent to D? true
    // Root of D: A
    // A equivalent to D after cut? false
    // Root of D after cut: C
}


type Item struct {
    ID   int
    Name string
}

func ExampleLinkCutTree() {
    tree := partition.NewLinkCutTree[Item]()
    a := Item{ID: 1, Name: "Root"}
    b := Item{ID: 2, Name: "Child"}
    c := Item{ID: 3, Name: "Leaf"}

    tree.Add(a)
    tree.Add(b)
    tree.Add(c)

    tree.Link(b, a)
    tree.Link(c, b)

    fmt.Println("Connected(a, c):", tree.Connected(a, c))
    if lca, ok := tree.LCA(b, c); ok {
        fmt.Println("LCA(b, c):", lca.ID, lca.Name)
    }
    if root, ok := tree.FindRoot(c); ok {
        fmt.Println("Root(c):", root.ID, root.Name)
    }
    // Output:
    // Connected(a, c): true
    // LCA(b, c): 2 Child
    // Root(c): 1 Root
}
