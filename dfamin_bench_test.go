package partition_test

import (
    "fmt"
    "math/rand"
    "reflect"
    "runtime"
    "sync"
    "testing"

    "github.com/flxch/partition"
)

// DFA minimization with every implementation of the package: the sequential
// Refinement (Moore's algorithm via RefineKey, parallel key evaluation via
// RefineKeyPar, and the representative variant RefinePred) and the concurrent
// ParRefinement (RefineKey and RefineFunc, several worker counts and queues).
//
// Run, for example, with
//
//	go test -run xxx -bench Minimize -benchmem -benchtime 3x
//	go test -run xxx -bench 'Minimize/random/n=100000' -benchmem -cpu 1,4,8
//
// and compare runs with benchstat (use -count 5 or more: on a busy machine the
// run-to-run variation is easily 10-20%). Per run the benchmark reports, besides ns/op,
// B/op and allocs/op:
//
//	blocks   size of the minimal automaton (identical for all variants)
//	steps    refinement steps of Refinement (each one evaluates all elements)
//	tasks    block evaluations of ParRefinement
//	stale    evaluations of ParRefinement that were discarded and retried
//	gc/op    garbage collection cycles
//
// All key and predicate functions are free of allocations, so that B/op and
// allocs/op show the library's own allocations. Before timing, every variant is
// verified against a reference partition.

// ---------------------------------------------------------------------------
// Inputs
// ---------------------------------------------------------------------------

type mzFamily struct {
    name  string
    sizes []int
    build func(n int) dfa
}

// twoLetters turns a DFA with one letter into one with two (equal) letters, so
// that every family can use the same allocation-free key functions.
func twoLetters(d dfa) dfa {
    out := dfa{delta: make([][]int, len(d.acc)), acc: d.acc}
    for s := range d.delta {
        out.delta[s] = []int{d.delta[s][0], d.delta[s][0]}
    }
    return out
}

var mzFamilies = []mzFamily{
    // Typical case: the minimal automaton is almost as large as the input.
    {"random", []int{1000, 10000, 100000}, func(n int) dfa {
        return randomDFA(rand.New(rand.NewSource(1)), n, 2, 0.5)
    }},
    // Many equivalent states (disjoint copies of one cycle of length 10): tiny
    // result, few rounds.
    {"copies", []int{1000, 10000, 100000}, func(n int) dfa {
        return twoLetters(cycleCopiesDFA(10, n/10)) // exactly n states; 10 after minimization
    }},
    // All states are distinct and are told apart one round at a time: as many
    // rounds as states, blocks that lag behind each other.
    {"chain", []int{500, 2000}, func(n int) dfa {
        return twoLetters(chainDFA(n))
    }},
}

// mzCache builds an input and its reference partition lazily, so that a
// -bench filter only pays for what it runs.
type mzCache struct {
    once sync.Once
    d    dfa
    ref  []int
}

var (
    mzCacheMu sync.Mutex
    mzCaches  = map[string]*mzCache{}
)

func mzInput(fam mzFamily, n int) (dfa, []int) {
    key := fmt.Sprintf("%s/%d", fam.name, n)
    mzCacheMu.Lock()
    c := mzCaches[key]
    if c == nil {
        c = &mzCache{}
        mzCaches[key] = c
    }
    mzCacheMu.Unlock()
    c.once.Do(func() {
        c.d = fam.build(n)
        if len(c.d.acc) != n {
            panic(fmt.Sprintf("input %s has %d states, want %d", fam.name, len(c.d.acc), n))
        }
        // The reference is Moore's algorithm on plain slices (see mooreReference).
        // For large inputs, the sequential RefineKey (verified against it in the
        // unit tests) is used instead.
        if n <= 2000 {
            c.ref = c.d.mooreReference()
        } else {
            m := mzSeqKey(1)(c.d).m
            c.ref = normalize(n, collectBlocks(m.Apply))
        }
    })
    return c.d, c.ref
}

// ---------------------------------------------------------------------------
// The implementations
// ---------------------------------------------------------------------------

// minimized is what both implementations offer for inspecting a result.
type minimized interface {
    Count() int
    Apply(head func(int), tail func(int, int))
}

type mzOutcome struct {
    m     minimized
    steps int64 // Refinement: refinement steps
    tasks int64 // ParRefinement: block evaluations
    stale int64 // ParRefinement: discarded evaluations
}

type mzImpl struct {
    name string
    // slow marks the representative variants: they split off one group per
    // block and step and need many steps, so they only run on small inputs.
    slow bool
    run  func(d dfa) mzOutcome
}

func (m mzImpl) allows(family string, n int) bool {
    if !m.slow {
        return true
    }
    limit := 10000
    if family == "chain" {
        limit = 1000
    }
    return n <= limit
}

// mzSeqKey: Refinement, Moore's algorithm. workers == 1 is RefineKey, more
// workers evaluate the keys concurrently (RefineKeyPar); the split is always
// sequential.
func mzSeqKey(workers int) func(d dfa) mzOutcome {
    return func(d dfa) mzOutcome {
        p := partition.NewRefinementInt(len(d.acc))
        key := func(s int) [3]int {
            return [3]int{b2i(d.acc[s]), p.Class(d.delta[s][0]), p.Class(d.delta[s][1])}
        }
        var steps int64
        if workers == 1 {
            for p.RefineKey(key) {
                steps++
            }
        } else {
            for p.RefineKeyPar(key, workers) {
                steps++
            }
        }
        return mzOutcome{m: p, steps: steps + 1} // +1: the last step splits nothing
    }
}

// mzSeqPred: Refinement, representative variant (RefinePred / RefinePredPar).
func mzSeqPred(workers int) func(d dfa) mzOutcome {
    return func(d dfa) mzOutcome {
        p := partition.NewRefinementInt(len(d.acc))
        pred := func(s, r int) bool {
            return d.acc[s] != d.acc[r] ||
                !p.Equivalent(d.delta[s][0], d.delta[r][0]) ||
                !p.Equivalent(d.delta[s][1], d.delta[r][1])
        }
        var steps int64
        if workers == 1 {
            for p.RefinePred(pred) {
                steps++
            }
        } else {
            for p.RefinePredPar(pred, workers) {
                steps++
            }
        }
        return mzOutcome{m: p, steps: steps + 1}
    }
}

// mzParKey: ParRefinement, signature grouping (RefineKey).
func mzParKey(workers int, newQueue func() partition.TaskQueue) func(d dfa) mzOutcome {
    return func(d dfa) mzOutcome {
        p := partition.NewParRefinementInt(len(d.acc))
        p.RefineKey(d.allocFreeKey(), workers, newQueue())
        return mzOutcome{m: p, tasks: p.Evaluations(), stale: p.StaleAborts()}
    }
}

// mzParFunc: ParRefinement, representative variant (RefineFunc).
func mzParFunc(workers int) func(d dfa) mzOutcome {
    return func(d dfa) mzOutcome {
        p := partition.NewParRefinementInt(len(d.acc))
        p.RefineFunc(d.splitFor(), workers, nil)
        return mzOutcome{m: p, tasks: p.Evaluations(), stale: p.StaleAborts()}
    }
}

func mzImpls() []mzImpl {
    heapQ := func() partition.TaskQueue { return partition.NewHeapQueue() }
    fifoQ := func() partition.TaskQueue { return partition.NewFIFOQueue() }
    workers := []int{1, 2, 4, 8}

    impls := []mzImpl{{name: "Refinement/RefineKey", run: mzSeqKey(1)}}
    for _, w := range workers[1:] {
        impls = append(impls, mzImpl{name: fmt.Sprintf("Refinement/RefineKeyPar/w=%d", w), run: mzSeqKey(w)})
    }
    for _, w := range workers {
        impls = append(impls, mzImpl{name: fmt.Sprintf("ParRefinement/RefineKey/w=%d", w), run: mzParKey(w, heapQ)})
    }
    impls = append(impls, mzImpl{name: "ParRefinement/RefineKey/fifo/w=4", run: mzParKey(4, fifoQ)})

    impls = append(impls, mzImpl{name: "Refinement/RefinePred", slow: true, run: mzSeqPred(1)})
    for _, w := range workers[1:] {
        impls = append(impls, mzImpl{name: fmt.Sprintf("Refinement/RefinePredPar/w=%d", w), slow: true, run: mzSeqPred(w)})
    }
    for _, w := range workers {
        impls = append(impls, mzImpl{name: fmt.Sprintf("ParRefinement/RefineFunc/w=%d", w), slow: true, run: mzParFunc(w)})
    }
    return impls
}

// ---------------------------------------------------------------------------
// The benchmark
// ---------------------------------------------------------------------------

func BenchmarkMinimize(b *testing.B) {
    impls := mzImpls()
    for _, fam := range mzFamilies {
        for _, n := range fam.sizes {
            fam, n := fam, n
            b.Run(fmt.Sprintf("%s/n=%d", fam.name, n), func(b *testing.B) {
                for _, impl := range impls {
                    if !impl.allows(fam.name, n) {
                        continue
                    }
                    impl := impl
                    b.Run(impl.name, func(b *testing.B) {
                        d, ref := mzInput(fam, n)

                        // Verify before timing: every variant must find the same
                        // minimal automaton.
                        first := impl.run(d)
                        if got := normalize(n, collectBlocks(first.m.Apply)); !reflect.DeepEqual(got, ref) {
                            b.Fatalf("%s computes a different partition than the reference", impl.name)
                        }

                        // Warm up (untimed): the first runs of a process or of a variant
                        // pay for growing the heap and for cold caches, which would
                        // penalize whichever variant happens to run first.
                        impl.run(d)
                        impl.run(d)

                        var before, after runtime.MemStats
                        runtime.GC()
                        runtime.ReadMemStats(&before)
                        b.ReportAllocs()
                        b.ResetTimer()
                        var out mzOutcome
                        for i := 0; i < b.N; i++ {
                            out = impl.run(d)
                        }
                        b.StopTimer()
                        runtime.ReadMemStats(&after)

                        b.ReportMetric(float64(out.m.Count()), "blocks")
                        switch {
                        case out.steps > 0:
                            b.ReportMetric(float64(out.steps), "steps")
                        default:
                            b.ReportMetric(float64(out.tasks), "tasks")
                            b.ReportMetric(float64(out.stale), "stale")
                        }
                        b.ReportMetric(float64(after.NumGC-before.NumGC)/float64(b.N), "gc/op")
                    })
                }
            })
        }
    }
}
