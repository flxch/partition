package partition_test

import (
    "math/rand"
    "reflect"
    "sync"
    "testing"

    "github.com/flxch/partition"
)

// sig is a comparable signature without allocations, so that the tests and
// benchmarks below measure the allocations of the library itself (partition.Key
// is built from a slice and allocates).
type sig struct {
    acc    bool
    c0, c1 partition.ClassID
}

// allocFreeKey is keyFor for automata with two letters, without allocations.
func (d dfa) allocFreeKey() func(*partition.View[int], int) sig {
    return func(v *partition.View[int], s int) sig {
        c0, ok0 := v.Class(d.delta[s][0])
        c1, ok1 := v.Class(d.delta[s][1])
        if !ok0 || !ok1 {
            return sig{}
        }
        return sig{d.acc[s], c0, c1}
    }
}

// The scratch space, the group maps and the blocks are pooled or allocated in
// slabs, and groups are partitioned in place: the number of allocations of a
// refinement must not grow with the number of tasks or splits. Before these
// optimizations it was about 3.3 per element (key) and 38-168 per element
// (representative); now it is about 0.02. The limit is deliberately generous
// (n/3): sync.Pool drops a quarter of its items at random under the race
// detector, which makes the group maps miss the pool more often. A regression
// such as a map per task or slices that are not reused exceeds it by far.
func TestAllocationsStayLow(t *testing.T) {
    rng := rand.New(rand.NewSource(5))
    n := 2000
    d := randomDFA(rng, n, 2, 0.5)
    split, key := d.splitFor(), d.allocFreeKey()
    limit := float64(n) / 3

    byFunc := testing.AllocsPerRun(5, func() {
        p := partition.NewParRefinementInt(n)
        p.RefineFunc(split, 1, nil)
    })
    byKey := testing.AllocsPerRun(5, func() {
        p := partition.NewParRefinementInt(n)
        p.RefineKey(key, 1, nil)
    })
    t.Logf("allocations per refinement of %d elements: RefineFunc=%.0f RefineKey=%.0f (limit %.0f)", n, byFunc, byKey, limit)
    if byFunc > limit || byKey > limit {
        t.Fatalf("too many allocations: RefineFunc=%.0f RefineKey=%.0f, limit %.0f", byFunc, byKey, limit)
    }
}

// The scratch space is pooled across refinements and workers. Many refinements
// of automata of very different sizes, running concurrently and in sequence,
// must not influence each other (stale buffer contents, blocks of another
// partition, ...). Run with -race.
func TestConcurrentRefinementsShareScratchPool(t *testing.T) {
    type job struct {
        n    int
        d    dfa
        want []int
    }
    rng := rand.New(rand.NewSource(77))
    var jobs []job
    // Sizes go up and down, so that buffers of earlier runs are reused by both
    // larger and smaller ones.
    for _, n := range []int{300, 20, 800, 5, 150, 1000, 2, 60, 500, 90} {
        d := randomDFA(rng, n, 2, 0.4)
        jobs = append(jobs, job{n, d, d.mooreReference()})
    }

    var wg sync.WaitGroup
    for g := 0; g < 8; g++ {
        wg.Add(1)
        go func(g int) {
            defer wg.Done()
            for round := 0; round < 4; round++ {
                for i, j := range jobs {
                    if (i+g+round)%2 == 0 {
                        p := partition.NewParRefinementInt(j.n)
                        p.RefineKey(j.d.keyFor(), 1+g%3, nil)
                        if !reflect.DeepEqual(normalize(j.n, p.Blocks()), j.want) {
                            t.Errorf("goroutine %d: RefineKey on n=%d differs from Moore", g, j.n)
                            return
                        }
                    } else {
                        p := partition.NewParRefinementInt(j.n)
                        p.RefineFunc(j.d.splitFor(), 1+g%3, nil)
                        if !reflect.DeepEqual(normalize(j.n, p.Blocks()), j.want) {
                            t.Errorf("goroutine %d: RefineFunc on n=%d differs from Moore", g, j.n)
                            return
                        }
                    }
                }
            }
        }(g)
    }
    wg.Wait()
}

// The finished partition must stay valid after its refinement is over, although
// the scratch space of the workers went back into the pool and is reused by
// later refinements: blocks, member arrays and slabs belong to the partition.
func TestPartitionSurvivesLaterRefinements(t *testing.T) {
    rng := rand.New(rand.NewSource(88))
    n := 400
    d := randomDFA(rng, n, 2, 0.4)
    first := partition.NewParRefinementInt(n)
    first.RefineKey(d.keyFor(), 4, nil)
    want := normalize(n, first.Blocks())
    count := first.Count()

    for i := 0; i < 20; i++ { // reuse the pooled scratch for other automata
        m := 50 + rng.Intn(500)
        other := randomDFA(rng, m, 2, 0.5)
        p := partition.NewParRefinementInt(m)
        p.RefineKey(other.keyFor(), 4, nil)
        p.RefineFunc(other.splitFor(), 2, nil)
    }
    if !reflect.DeepEqual(normalize(n, first.Blocks()), want) || first.Count() != count {
        t.Fatal("a finished partition changed after later refinements")
    }
}

// Refining an already refined partition again is allowed and changes nothing.
func TestRefineTwice(t *testing.T) {
    rng := rand.New(rand.NewSource(99))
    n := 200
    d := randomDFA(rng, n, 2, 0.4)
    want := d.mooreReference()
    p := partition.NewParRefinementInt(n)
    p.RefineKey(d.keyFor(), 2, nil)
    p.RefineFunc(d.splitFor(), 2, nil)
    if !reflect.DeepEqual(normalize(n, p.Blocks()), want) {
        t.Fatal("refining a stable partition again must not change it")
    }
}

// Library allocations of one refinement (compare with the numbers in the
// package documentation of the optimization).
func BenchmarkAllocKey(b *testing.B) {
    rng := rand.New(rand.NewSource(1))
    n := 100000
    d := randomDFA(rng, n, 2, 0.5)
    key := d.allocFreeKey()
    for _, workers := range []int{1, 4} {
        b.Run("w"+string(rune('0'+workers)), func(b *testing.B) {
            b.ReportAllocs()
            for i := 0; i < b.N; i++ {
                p := partition.NewParRefinementInt(n)
                p.RefineKey(key, workers, nil)
            }
        })
    }
}

func BenchmarkAllocFunc(b *testing.B) {
    rng := rand.New(rand.NewSource(1))
    n := 20000
    d := randomDFA(rng, n, 2, 0.5)
    split := d.splitFor()
    b.ReportAllocs()
    b.ResetTimer()
    for i := 0; i < b.N; i++ {
        p := partition.NewParRefinementInt(n)
        p.RefineFunc(split, 1, nil)
    }
}
