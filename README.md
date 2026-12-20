# Partition Package

This Go package provides efficient generic data structures and
algorithms for partition refinement and union-find (disjoint-set)
management. Partition refinement is a process that starts with a
coarse partition (all elements in one block) and iteratively splits
blocks into smaller ones based on certain criteria, until a desired
partitioning is achieved. Union-find (disjoint-set) data structure
efficiently manage dynamic connectivity and component queries.
Connectivity between elements is reflexive, symmetric, and transitive.
Union-find starts with singletons and components can be merged.

A prominent application of partition refinement is DFA
minimization. See [Partition
refinement](https://en.wikipedia.org/wiki/Partition_refinement) at
Wikipedia for further details, applications, and links.  See the
Wikipedia web page for the [union-find data
structure](https://en.wikipedia.org/wiki/Disjoint-set_data_structure).

## Package Features

- High-performance, generic partition refinement and union-find data
  structures
- Modern Go iterators for partition refinement and union find
- Optimized contiguous integer fast-paths ($0 \dots n-1$) bypassing
  generic map lookups
- Efficient memory pooling for partition refinement blocks to minimize
  allocations

## Performance & Design

The library is designed with a dual-mode architecture:
1. **Generic Support**: Works seamlessly with any `comparable` Go type
   using internal hash maps for element-to-index tracking.
2. **Contiguous Integer Fast-Paths**: Specialized constructors
   (`NewRefinementInt`, `NewUnionFindInt`) allow working directly with
   dense integer ranges ($0 \dots n-1$), eliminating hash map overhead
   and GC pressure through zero-allocation slice indexing.
3. **Object Pooling**: Partition refinement internally pools block
   allocations (`block[T]`) to accelerate iterative refinement loops.

## Partition Refinement Example

```go
package main

import (
    "fmt"
    "slices"
    "github.com/flxch/partition"
)

func main() {
    // Create a partition over int with a single block containing the elements 0, ..., 5.
    p := partition.NewRefinementInt(6)

    // Refine splits every block by a set of elements. A block that is contained in
    // the set completely is not split, and elements that are listed twice or are not
    // tracked are harmless.
    fmt.Println(p.Refine([]int{1, 2, 1, 99})) // splits {1,2} off
    fmt.Println(p.Refine([]int{1, 2}))        // {1,2} is a block: nothing to separate
    fmt.Println(p.Refine([]int{0, 1, 2, 3, 4, 5}))

    // Write the blocks of the resulting partition blocks to the slice blocks.
    blocks := make([][]int, p.Count())
    p.Apply(func(a int) { blocks[a] = []int{a} }, func(a, b int) { blocks[a] = append(blocks[a], b) })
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
    // [0 3 4 5]
    // [1 2]
}
```

## Union-Find (Disjoint-Set) Example

```go
package main

import (
    "fmt"
    "slices"
    "sort"
    "github.com/flxch/partition"
)

func main() {
    // Create a union-find for strings.
    uf := partition.NewUnionFind([]string{"banana", "apple", "tomato", "papaya", "icecream"})

    // Merge some blocks.
    uf.Union("banana", "apple")
    uf.Union("papaya", "icecream")
    uf.Union("apple", "papaya")

    fmt.Println("Number of blocks:", uf.Count())
    fmt.Println("Size of the block that contains apple:", uf.Size())
    fmt.Println("Are banana and papaya in the same block?", uf.Equivalent("banana", "papaya"))

    fmt.Println("Block representatives:", uf.Representatives())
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
    // Block representatives: [banana tomato]
    // Blocks:
    // [apple banana icecream papaya]
    // [tomato]
}
```

## Contributing

Contributions and suggestions are welcome! Please open issues or pull
requests.
