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
    "maps"
    "slices"
    "github.com/flxch/partition"
)

func main() {
    elems := []string{"banana", "apple", "tomato", "broccoli", "cucumber", "kiwi", "potato", "cherry", "orange", "icecream"}
    likedByMinions := []string{"banana", "apple", "papaya", "icecream"}
    isFruit := []string{"apple", "banana", "kiwi", "cherry", "orange"}

    // Refine set of elements, starting from the trivial partition consisting of
    // a single block.  Write the blocks of the resulting partition blocks to
    // the slice map at the end.
    blocks := make(map[string][]string, len(elems))
    partition.RefineFunc(func(a string) { blocks[a] = []string{a}}, func(a, b string) { blocks[a] = append(blocks[a], b) },
        elems,
        func(i int, s string) bool { return i == 1 && slices.Contains(likedByMinions, s) || i == 2 && slices.Contains(isFruit, s) })
    // Note that there is no guarantee how the elements in a slice are ordered
    // and at under which key a block appears in the map.

    // Make the smallest element of a block the key of the block.
    for k, b := range blocks {
        delete(blocks, k)
        slices.Sort(b)
        blocks[b[0]] = b
    }
    // Print blocks sorted in the order of the blocks' smallest element.
    for _, v := range slices.Sorted(maps.Keys(blocks)) {
        fmt.Println(blocks[v])
    }

    // Output:
    // [apple banana]
    // [broccoli cucumber potato tomato]
    // [cherry kiwi orange]
    // [icecream]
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
    uf := partition.NewUnionFind("banana", "apple", "tomato", "papaya", "icecream")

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
