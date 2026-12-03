package partition_test

import (
    "slices"
    "sort"
    "testing"

    "github.com/flxch/partition"
)

func TestEulerTourTreeBasic(t *testing.T) {
    ett := partition.NewEulerTourTree(func(a, b string) bool { return a < b })

    // Add nodes
    ett.Add("A")
    ett.Add("B")
    ett.Add("C")
    ett.Add("D")

    if ett.Equivalent("A", "B") {
        t.Errorf("A and B should not be equivalent initially")
    }

    // Link A-B, B-C, C-D
    if err := ett.Link("A", "B"); err != nil {
        t.Fatalf("unexpected error linking A-B: %v", err)
    }
    if err := ett.Link("B", "C"); err != nil {
        t.Fatalf("unexpected error linking B-C: %v", err)
    }
    if err := ett.Link("C", "D"); err != nil {
        t.Fatalf("unexpected error linking C-D: %v", err)
    }

    if !ett.Equivalent("A", "D") {
        t.Errorf("A and D should be equivalent after linking A-B-C-D")
    }

    rootA, err := ett.Root("D")
    if err != nil {
        t.Fatalf("unexpected error getting root of D: %v", err)
    }
    if rootA != "A" {
        t.Errorf("expected root of D to be A, got %v", rootA)
    }

    // Cut B-C
    if err := ett.Cut("B", "C"); err != nil {
        t.Fatalf("unexpected error cutting B-C: %v", err)
    }

    if ett.Equivalent("A", "D") {
        t.Errorf("A and D should not be equivalent after cutting B-C")
    }

    if !ett.Equivalent("A", "B") {
        t.Errorf("A and B should still be equivalent")
    }

    if !ett.Equivalent("C", "D") {
        t.Errorf("C and D should still be equivalent")
    }
}

func TestEulerTourTreeBlocksAndRoots(t *testing.T) {
    ett := partition.NewEulerTourTree(func(a, b int) bool { return a < b })

    for i := 0; i < 6; i++ {
        ett.Add(i)
    }

    ett.Link(0, 1)
    ett.Link(1, 2)
    ett.Link(3, 4)

    rootElems := ett.RootElems()
    sort.Ints(rootElems)

    blocks := ett.Blocks()
    for _, b := range blocks {
        slices.Sort(b)
    }
    sort.Slice(blocks, func(i, j int) bool { return blocks[i][0] < blocks[j][0] })

    expectedBlocks := [][]int{
        {0, 1, 2},
        {3, 4},
        {5},
    }

    if len(blocks) != len(expectedBlocks) {
        t.Fatalf("expected %d blocks, got %d", len(expectedBlocks), len(blocks))
    }

    for i := range blocks {
        if !slices.Equal(blocks[i], expectedBlocks[i]) {
            t.Errorf("block %d: expected %v, got %v", i, expectedBlocks[i], blocks[i])
        }
    }
}
