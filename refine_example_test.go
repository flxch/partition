package partition_test

import (
	"fmt"

	"github.com/flxch/partition"
)

// Minimize a DFA with RefinePred. States 0..3 form a cycle 0 -> 1 -> 2 -> 3 -> 0
// over a single letter, and states 0 and 2 are accepting, so opposite states
// behave the same and the minimal automaton has two states.
//
// The predicate receives the partition p and the representative rep of the
// block of s. It compares s with rep in terms of the partition itself: s is
// separated from rep if the acceptance differs or if the successors are not
// (yet) in the same block. While a step is evaluated, p does not change.
func ExampleRefinePred() {
	delta := []int{1, 2, 3, 0}
	accepting := []bool{true, false, true, false}

	pred := func(p *partition.Refinement[int], s, rep int) bool {
		return accepting[s] != accepting[rep] || !p.Equivalent(delta[s], delta[rep])
	}

	var blocks [][]int
	index := map[int]int{}
	head := func(h int) {
		index[h] = len(blocks)
		blocks = append(blocks, []int{h})
	}
	tail := func(h, x int) { blocks[index[h]] = append(blocks[index[h]], x) }

	partition.RefinePred(head, tail, []int{0, 1, 2, 3}, pred)

	fmt.Println(sortedBlocks(blocks))
	// Output: [[0 2] [1 3]]
}

// The same with Moore's algorithm: the key of a state is its signature, i.e.,
// its acceptance and the classes of its successors. One step splits a block into
// one block per distinct signature, so fewer steps are needed.
func ExampleRefinement_RefineKey() {
	delta := []int{1, 2, 3, 0}
	accepting := []bool{true, false, true, false}

	p := partition.NewRefinementInt(4)
	key := func(s int) partition.Key {
		acc := uint64(0)
		if accepting[s] {
			acc = 1
		}
		return partition.MakeKey(acc, uint64(p.Class(delta[s])))
	}
	steps := 0
	for p.RefineKey(key) { // true as long as a block was split
		steps++
	}

	fmt.Println("steps that split a block:", steps)
	fmt.Println("blocks:", p.Count())
	fmt.Println("0 ~ 2:", p.Equivalent(0, 2), " 0 ~ 1:", p.Equivalent(0, 1))
	// Output:
	// steps that split a block: 1
	// blocks: 2
	// 0 ~ 2: true  0 ~ 1: false
}

// Refine splits every block by a set of elements. A block that is contained in
// the set completely is not split, and elements that are listed twice or are not
// tracked are harmless.
func ExampleRefinement_Refine() {
	p := partition.NewRefinementInt(6)

	fmt.Println(p.Refine([]int{1, 2, 1, 99})) // splits {1,2} off
	fmt.Println(p.Refine([]int{1, 2}))        // {1,2} is a block: nothing to separate
	fmt.Println(p.Refine([]int{0, 1, 2, 3, 4, 5}))
	fmt.Println(sortedBlocks(collectBlocks(p.Apply)))
	// Output:
	// true
	// false
	// false
	// [[0 3 4 5] [1 2]]
}

// The classes of the blocks are the numbers 0, ..., Count()-1, so they can be
// used as indices: here they are the states of the minimal automaton.
//
// The automaton has six states over the letters a and b; the states i and i+3
// behave in the same way, so the minimal automaton has three states.
func ExampleRefinement_Class() {
	delta := [][2]int{{1, 0}, {2, 0}, {2, 0}, {4, 3}, {5, 3}, {5, 3}} // delta[s][letter]
	accepting := []bool{false, false, true, false, false, true}

	p := partition.NewRefinementInt(len(delta))
	key := func(s int) [3]int {
		acc := 0
		if accepting[s] {
			acc = 1
		}
		return [3]int{acc, p.Class(delta[s][0]), p.Class(delta[s][1])}
	}
	for p.RefineKey(key) {
	}

	// The transitions of the minimal automaton: every state of a block has the
	// same successors, so any state can stand for its block.
	minimal := make([][2]int, p.Count())
	for s := range delta {
		minimal[p.Class(s)] = [2]int{p.Class(delta[s][0]), p.Class(delta[s][1])}
	}

	fmt.Println("states:", p.Count())
	fmt.Println(sortedBlocks(p.Blocks()))
	fmt.Println("start state is in the same block as state 3:", p.Equivalent(0, 3))
	fmt.Println("transitions:", len(minimal))
	// Output:
	// states: 3
	// [[0 3] [1 4] [2 5]]
	// start state is in the same block as state 3: true
	// transitions: 3
}
