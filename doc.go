package partition

// Package partition provides data structures and functions for set partition
// refinement and union-find (disjoint-set) management.


// TODOs:
// - Add unit tests for corner cases.
// - Renaming: "class" instead of "block"?

// - Add fast path for partition refinement over a prefix of the integers.
//   Instead of using a map use a slice where an element is also the slice
//   index with the element's block.

// - Add Iterators for the representatives and a block.
