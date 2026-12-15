package partition

// Package partition provides high-performance, generic data structures and
// algorithms for set partition refinement and disjoint-set (union-find)
// management.
//
//  Core Data Structures
//
// 1. Refinement[T comparable] / RefinementInt:
//    Implements set partition refinement, starting from a trivial partition where
//    all elements reside in a single block, and iteratively splitting blocks based
//    on splitter subsets or boolean refinement functions (`Refine`, `RefineFunc`).
//    It includes memory pooling for internal block allocations and a specialized
//    integer fast-path (`NewRefinementInt`) for contiguous integer elements $0
//    \dots n-1$.
//
// 2. UnionFind[T comparable] / UnionFindInt:
//    Implements a disjoint-set (union-find) data structure supporting efficient
//    union, find, equivalence queries, and component sizing with path compression
//    and union-by-size.  It supports both arbitrary comparable types and
//    zero-allocation integer fast-paths.
//
// Iterators & Go Idioms
//
// The package supports modern Go iterator patterns for traversing block
// representatives, individual blocks, and collection elements.
//
// TODOs:
//
// - RefineFunc with a single function for refinement and one for termination.
// - Parallelize partition refinement with workers.
// - Add unit tests for corner cases.

