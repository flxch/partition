package partition_test

import (
    "fmt"
    "slices"
    "sort"
    "github.com/flxch/partition"
)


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
    uf := partition.NewUnionFind([]string{"banana", "apple", "tomato", "papaya", "icecream"})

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
