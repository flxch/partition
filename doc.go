// Package partition implements partition refinement: starting with a single
// block that contains all elements, blocks are split until no block can be
// split any more. A typical use is the minimization of a deterministic finite
// automaton: the states are the elements, and two states are separated as long
// as they have different acceptance or lead to separated states.
//
// There are two implementations with the same idea but different execution:
//
//   - Refinement refines in steps that the caller drives: every step looks at
//     all elements of the blocks that are still splittable, and splits the
//     blocks. All keys of a step are computed against the partition as it was
//     at the beginning of the step, so a callback can query the partition (for
//     example, Equivalent or Class of the successors of a state). Steps can
//     evaluate the callbacks with several goroutines (SetWorkers).
//   - ParRefinement refines asynchronously: blocks are refined by several
//     workers independently of each other, each at its own pace. It is meant for
//     large inputs and expensive callbacks. A View, passed to the callback,
//     enforces that the partition is consulted at the right level.
//
// Both can refine by a predicate against a representative of the block
// (Refinement.RefinePred, ParRefinement.RefineFunc), or by signatures, as in
// Moore's algorithm (Refinement.RefineKey, ParRefinement.RefineKey).
//
// Elements are comparable values. If they are the integers 0, ..., n-1,
// NewRefinementInt and NewParRefinementInt are cheaper than NewRefinement and
// NewParRefinement because they need no map from elements to indices.
package partition
