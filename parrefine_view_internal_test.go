package partition

// White-box tests. They construct blocks by hand and inject states (stale
// block pointers, half-refined partitions) that cannot be produced through the
// exported API on demand: torn reads, for instance, depend on a goroutine being
// descheduled at one exact instruction. Everything that can be tested through
// the exported API lives in par_refine_test.go (package partition_test).

import "testing"

func seq(n int) []int {
    s := make([]int, n)
    for i := range s {
        s[i] = i
    }
    return s
}

func TestNextIter(t *testing.T) {
    if nextIter(3, 1) != finalIter || nextIter(3, 0) != finalIter || nextIter(3, 2) != 4 {
        t.Fatal("nextIter wrong")
    }
}

func TestViewIterationRule(t *testing.T) {
    p := NewParRefinement(seq(4)) // root block at level 0
    root := p.hooks[0].Load()

    // A task at level 0 may look at the level-0 block.
    v0 := &View[int]{p: p, blk: root, iter: 0}
    if !v0.Equivalent(0, 1) || v0.stale {
        t.Fatal("level 0 may read a level-0 block")
    }

    // A task at level 1 must not read a level-0 block: stale + false.
    v1 := &View[int]{p: p, blk: root, iter: 1}
    if v1.Equivalent(0, 1) || !v1.stale {
        t.Fatal("level 1 reading a level-0 block must be stale")
    }
    if v1.Equivalent(0, 0) {
        t.Fatal("a stale view must answer negatively")
    }

    // A block that is further along may be read.
    root.iter.Store(2)
    v1 = &View[int]{p: p, blk: root, iter: 1}
    if !v1.Equivalent(0, 1) || v1.stale {
        t.Fatal("level 1 may read a level-2 block")
    }
}

// The view answers about P_k exactly, even if blocks have been refined further.
func TestViewReadsLevelSnapshot(t *testing.T) {
    p := NewParRefinement(seq(4))
    root := p.hooks[0].Load()
    // Simulate: at level 0 the root was split into {0,1} (root) and {2,3} (nb);
    // at level 1 nb was split into {2} (nb) and {3} (nb2).
    nb := p.splitBlock(root, 0, []int{2, 3}, []int{0, 1})
    nb2 := p.splitBlock(nb, 1, []int{3}, []int{2})
    if root.iter.Load() != 1 || nb.iter.Load() != finalIter || nb2.iter.Load() != finalIter {
        t.Fatalf("unexpected levels %d %d %d", root.iter.Load(), nb.iter.Load(), nb2.iter.Load())
    }
    rootV := func(k int32) *View[int] { return &View[int]{p: p, blk: root, iter: k} }

    // P_0 = {0123}: everything is equivalent although 2 and 3 are separated now.
    if v := rootV(0); !v.Equivalent(2, 3) || !v.Equivalent(0, 3) || v.stale {
        t.Fatal("P_0 must see one block")
    }
    // P_1 = {01}{23}: 2 and 3 are still equivalent, 0 and 2 are not.
    if v := rootV(1); !v.Equivalent(2, 3) || v.Equivalent(0, 2) || v.stale {
        t.Fatal("P_1 must see {01}{23}")
    }
    // P_2 = {01}{2}{3}. The block {0,1} must have completed round 1 first.
    v := rootV(2)
    if v.Equivalent(0, 1) || !v.stale {
        t.Fatal("P_2 is not known for a level-1 block: must be stale")
    }
    root.iter.Store(2)
    if v := rootV(2); v.Equivalent(2, 3) || v.Equivalent(0, 2) || !v.Equivalent(0, 1) || v.stale {
        t.Fatal("P_2 must see {01}{2}{3}")
    }
}

// A block pointer loaded long ago must not be combined with a fresh one: x may
// have left the block in between (torn read), which used to yield a wrong
// "same block" answer.
func TestViewTornRead(t *testing.T) {
    p := NewParRefinement(seq(4))
    root := p.hooks[0].Load()
    staleX := p.hooks[0].Load() // reader loads x=0's block (root) ...
    // ... then x=0 and 1 are split off at level 0, and root continues with {2,3}
    // at levels 1 and 2.
    nb := p.splitBlock(root, 0, []int{0, 1}, []int{2, 3})
    root.iter.Store(2)
    nb.iter.Store(2)

    v := &View[int]{p: p, blk: root, iter: 2}
    // ... and the reader loads y=2's block, which is root again.
    if v.same(0, 2, staleX, p.hooks[2].Load()) || !v.stale {
        t.Fatal("a torn read must make the view stale, not answer \"same block\"")
    }
    // Without the stale pointer the answer is "different blocks" (P_2).
    v = &View[int]{p: p, blk: root, iter: 2}
    if v.Equivalent(0, 2) || v.stale {
        t.Fatal("0 and 2 are in different blocks of P_2")
    }
}

func TestViewClass(t *testing.T) {
    p := NewParRefinement(seq(4))
    root := p.hooks[0].Load()
    // Level 0: root split into {0,1} and {2,3}; level 1: {2,3} into {2}, {3}.
    nb := p.splitBlock(root, 0, []int{2, 3}, []int{0, 1})
    p.splitBlock(nb, 1, []int{3}, []int{2})
    root.iter.Store(2)
    cls := func(k int32, x int) (ClassID, bool) {
        v := &View[int]{p: p, blk: root, iter: k}
        return v.Class(x)
    }
    same := func(k int32, x, y int) bool {
        cx, ok1 := cls(k, x)
        cy, ok2 := cls(k, y)
        if !ok1 || !ok2 {
            t.Fatalf("level %d: class of %d or %d unknown", k, x, y)
        }
        return cx == cy
    }
    if !same(0, 0, 3) || !same(0, 2, 3) {
        t.Fatal("P_0 has a single class")
    }
    if !same(1, 2, 3) || same(1, 0, 2) || !same(1, 0, 1) {
        t.Fatal("P_1 must be {01}{23}")
    }
    if same(2, 2, 3) || same(2, 0, 2) || !same(2, 0, 1) {
        t.Fatal("P_2 must be {01}{2}{3}")
    }
    // Class agrees with Equivalent.
    for k := int32(0); k <= 2; k++ {
        for x := 0; x < 4; x++ {
            for y := 0; y < 4; y++ {
                v := &View[int]{p: p, blk: root, iter: k}
                if v.Equivalent(x, y) != same(k, x, y) {
                    t.Fatalf("level %d: Class and Equivalent disagree on %d,%d", k, x, y)
                }
            }
        }
    }
    // Too old: level 3 is not known for the block {0,1} (level 2).
    v := &View[int]{p: p, blk: root, iter: 3}
    if _, ok := v.Class(0); ok || !v.stale {
        t.Fatal("a block that has not reached the level must make the view stale")
    }
    // Untracked elements have no class and do not make the view stale.
    v = &View[int]{p: p, blk: root, iter: 0}
    if _, ok := v.Class(99); ok || v.stale {
        t.Fatal("untracked element")
    }
}

func TestViewClassTornRead(t *testing.T) {
    p := NewParRefinement(seq(4))
    root := p.hooks[0].Load()
    loaded := p.hooks[0].Load()                           // reader loads x=0's block (root) ...
    nb := p.splitBlock(root, 0, []int{0, 1}, []int{2, 3}) // ... x=0 leaves it
    root.iter.Store(2)
    nb.iter.Store(2)
    v := &View[int]{p: p, blk: root, iter: 2}
    if _, ok := v.classOf(0, loaded); ok || !v.stale {
        t.Fatal("a stale block pointer must not yield a class")
    }
    v = &View[int]{p: p, blk: root, iter: 2}
    c0, ok0 := v.Class(0)
    c2, ok2 := v.Class(2)
    if !ok0 || !ok2 || c0 == c2 {
        t.Fatal("0 and 2 are in different classes of P_2")
    }
}

func TestViewUntracked(t *testing.T) {
    p := NewParRefinement(seq(3))
    v := &View[int]{p: p, blk: p.hooks[0].Load(), iter: 0}
    if v.Equivalent(0, 99) || v.Equivalent(98, 99) {
        t.Fatal("untracked elements are never equivalent")
    }
    if v.stale {
        t.Fatal("untracked elements must not make the view stale")
    }
}

func TestViewRep(t *testing.T) {
    p := NewParRefinement([]string{"a", "b", "c"})
    v := &View[string]{p: p, blk: p.hooks[0].Load()}
    if v.Rep() != "a" {
        t.Fatalf("Rep = %q", v.Rep())
    }
}

// The group of the first member (the representative) keeps the block, so Rep()
// stays the same element for the retried evaluations of that block.
func TestKeyRepresentativeKeepsBlockIdentity(t *testing.T) {
    p := NewParRefinement(seq(10))
    root := p.hooks[0].Load()
    p.RefineKey(func(_ *View[int], x int) int { return x % 2 }, 1, nil)
    if p.hooks[0].Load() != root || p.hooks[2].Load() != root || p.hooks[1].Load() == root {
        t.Fatal("the group of the first member must keep the block")
    }
}
