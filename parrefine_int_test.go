package partition_test

import (
    "math/rand"
    "reflect"
    "sync"
    "testing"

    "github.com/flxch/partition"
)

func TestNewParRefinementInt(t *testing.T) {
    for _, n := range []int{0, 1, 2, 5, 1000} {
        p := partition.NewParRefinementInt(n)
        if p.Len() != n {
            t.Fatalf("n=%d: Len = %d", n, p.Len())
        }
        want := 1
        if n == 0 {
            want = 0
        }
        if p.Count() != want {
            t.Fatalf("n=%d: Count = %d, want %d", n, p.Count(), want)
        }
        if blocks := p.Blocks(); n > 0 && (len(blocks) != 1 || len(blocks[0]) != n) {
            t.Fatalf("n=%d: want one block with all elements", n)
        }
    }
}

func TestNewParRefinementIntNegativePanics(t *testing.T) {
    defer func() {
        if recover() == nil {
            t.Fatal("expected panic for n < 0")
        }
    }()
    partition.NewParRefinementInt(-1)
}

// Integers outside 0..n-1 are untracked, for the partition and for the view.
func TestIntUntracked(t *testing.T) {
    const n = 10
    p := partition.NewParRefinementInt(n)
    for _, x := range []int{-1, n, n + 5, -1 << 40} {
        if p.Equivalent(x, 0) || p.Equivalent(0, x) || p.Equivalent(x, x) {
            t.Fatalf("untracked %d must not be equivalent to anything", x)
        }
    }
    if !p.Equivalent(0, n-1) || !p.Equivalent(3, 3) {
        t.Fatal("tracked elements of the trivial partition are equivalent")
    }

    checked := false
    var mu sync.Mutex
    p.RefineKey(func(v *partition.View[int], x int) int {
        for _, u := range []int{-1, n, 1 << 40} {
            if _, ok := v.Class(u); ok {
                t.Errorf("Class(%d) must report false", u)
            }
            if v.Equivalent(u, 0) {
                t.Errorf("Equivalent(%d, 0) must be false", u)
            }
        }
        // Untracked elements must not make the view stale.
        if _, ok := v.Class(x); !ok {
            t.Errorf("view must not be stale after untracked lookups (x=%d)", x)
        }
        mu.Lock()
        checked = true
        mu.Unlock()
        return x % 2
    }, 2, nil)
    if !checked {
        t.Fatal("key function never ran")
    }
}

// The fast path computes the same partition as the general constructor and the
// sequential Moore reference, for both variants, all queues and worker counts.
func TestIntMatchesGeneralAndMoore(t *testing.T) {
    rng := rand.New(rand.NewSource(606))
    for round := 0; round < 30; round++ {
        n := 2 + rng.Intn(150)
        d := randomDFA(rng, n, 1+rng.Intn(3), 0.3)
        want := d.mooreReference()
        for _, qf := range queues {
            for _, workers := range []int{1, 4} {
                a := partition.NewParRefinementInt(n)
                a.RefineFunc(d.splitFor(), workers, qf.new(1))
                b := partition.NewParRefinementInt(n)
                b.RefineKey(d.keyFor(), workers, qf.new(1))
                c := partition.NewParRefinement(ints(n))
                c.RefineKey(d.keyFor(), workers, qf.new(1))
                for name, p := range map[string]*partition.ParRefinement[int]{"int/func": a, "int/key": b, "general/key": c} {
                    if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
                        t.Fatalf("round %d n=%d queue=%s workers=%d: %s differs from Moore", round, n, qf.name, workers, name)
                    }
                }
            }
        }
    }
}

func TestRefineAsyncIntWrappers(t *testing.T) {
    rng := rand.New(rand.NewSource(607))
    n := 150
    d := randomDFA(rng, n, 2, 0.4)
    want := d.mooreReference()

    blocks := collectBlocks(func(head func(int), tail func(int, int)) {
        partition.RefineFuncAsyncInt(head, tail, n, d.splitFor(), 4, nil)
    })
    if !reflect.DeepEqual(normalize(n, blocks), want) {
        t.Fatal("RefineFuncAsyncInt differs from Moore reference")
    }
    blocks = collectBlocks(func(head func(int), tail func(int, int)) {
        partition.RefineKeyAsyncInt(head, tail, n, d.keyFor(), 4, partition.NewFIFOQueue())
    })
    if !reflect.DeepEqual(normalize(n, blocks), want) {
        t.Fatal("RefineKeyAsyncInt differs from Moore reference")
    }

    called := false
    mark := func(int) { called = true }
    partition.RefineFuncAsyncInt(mark, nil, 0, d.splitFor(), 2, nil)
    partition.RefineKeyAsyncInt(mark, nil, 0, d.keyFor(), 2, nil)
    if called {
        t.Fatal("n == 0 must not call head")
    }
    var heads []int
    partition.RefineKeyAsyncInt(func(x int) { heads = append(heads, x) }, nil, 1, d.keyFor(), 2, nil)
    if !reflect.DeepEqual(heads, []int{0}) {
        t.Fatalf("n == 1: heads = %v", heads)
    }
}

// Apply, Count, Blocks and Equivalent only read the finished partition: they
// are repeatable and may run concurrently (checked by the race detector).
func TestQueriesRepeatableAndConcurrent(t *testing.T) {
    rng := rand.New(rand.NewSource(608))
    n := 300
    d := randomDFA(rng, n, 2, 0.5)
    for _, c := range constructors {
        p := c.new(n)
        p.RefineKey(d.keyFor(), 4, nil)
        want := normalize(n, p.Blocks())
        count := p.Count()
        if count != len(p.Blocks()) {
            t.Fatalf("%s: Count %d != len(Blocks) %d", c.name, count, len(p.Blocks()))
        }

        var wg sync.WaitGroup
        for g := 0; g < 8; g++ {
            wg.Add(1)
            go func() {
                defer wg.Done()
                for i := 0; i < 20; i++ {
                    if got := normalize(n, p.Blocks()); !reflect.DeepEqual(got, want) {
                        t.Errorf("%s: Blocks changed between calls", c.name)
                        return
                    }
                    if p.Count() != count {
                        t.Errorf("%s: Count changed between calls", c.name)
                        return
                    }
                    seen := 0
                    p.Apply(func(int) { seen++ }, func(int, int) { seen++ })
                    if seen != n {
                        t.Errorf("%s: Apply visited %d of %d elements", c.name, seen, n)
                        return
                    }
                    _ = p.Equivalent(i, i+1)
                }
            }()
        }
        wg.Wait()
    }
}

// Blocks reports the elements of every block in input order, and tail receives
// the first element of the block as its first argument.
func TestBlocksAndApplyOrder(t *testing.T) {
    p := partition.NewParRefinementInt(10)
    p.RefineKey(func(_ *partition.View[int], x int) int { return x % 3 }, 1, nil)
    want := [][]int{{0, 3, 6, 9}, {1, 4, 7}, {2, 5, 8}}
    if got := p.Blocks(); !reflect.DeepEqual(got, want) {
        t.Fatalf("Blocks = %v, want %v", got, want)
    }
    var heads []int
    firsts := map[int]int{}
    p.Apply(func(h int) { heads = append(heads, h) }, func(h, x int) {
        if x%3 != h%3 || x <= h {
            t.Errorf("tail(%d, %d): not the same block or not in input order", h, x)
        }
        firsts[x] = h
    })
    if !reflect.DeepEqual(heads, []int{0, 1, 2}) || len(firsts) != 7 {
        t.Fatalf("heads=%v tails=%d", heads, len(firsts))
    }
}
