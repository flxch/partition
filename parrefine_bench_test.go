package partition_test

import (
    "math/rand"
    "testing"

    "github.com/flxch/partition"
)

// Benchmarks of the general constructor against the fast path for the elements
// 0, ..., n-1 (NewParRefinementInt). Run with, e.g.:
//
//	go test -run xxx -bench 'New|Equivalent|Queries|KeyDFA' -benchmem

const benchN = 1_000_000

type constructor struct {
    name string
    new  func(n int) *partition.ParRefinement[int]
}

var constructors = []constructor{
    {"general", func(n int) *partition.ParRefinement[int] { return partition.NewParRefinement(ints(n)) }},
    {"int", partition.NewParRefinementInt},
}

func refinedResidue(c constructor, n int) *partition.ParRefinement[int] {
    p := c.new(n)
    p.RefineKey(func(_ *partition.View[int], x int) int { return x % 1000 }, 1, nil)
    return p
}

// Construction: the general version builds a map from elements to indices.
func BenchmarkNew(b *testing.B) {
    for _, c := range constructors {
        b.Run(c.name, func(b *testing.B) {
            b.ReportAllocs()
            for i := 0; i < b.N; i++ {
                _ = c.new(benchN)
            }
        })
    }
}

// Lookups: every Equivalent call translates two elements to indices.
func BenchmarkEquivalent(b *testing.B) {
    for _, c := range constructors {
        b.Run(c.name, func(b *testing.B) {
            p := refinedResidue(c, benchN)
            b.ResetTimer()
            for i := 0; i < b.N; i++ {
                for x := 0; x < benchN-1000; x += 7 {
                    _ = p.Equivalent(x, x+1000)
                }
            }
        })
    }
}

// Queries on a finished partition: Apply, Count and Blocks.
func BenchmarkQueries(b *testing.B) {
    for _, c := range constructors {
        b.Run(c.name, func(b *testing.B) {
            p := refinedResidue(c, benchN)
            b.ReportAllocs()
            b.ResetTimer()
            for i := 0; i < b.N; i++ {
                n := 0
                p.Apply(func(int) { n++ }, func(int, int) { n++ })
                _ = p.Count()
                _ = p.Blocks()
            }
        })
    }
}

// The whole pipeline: construction, refinement (signature variant, one worker)
// and Apply, including the slice of elements that the caller has to provide to
// the general version.
func BenchmarkKeyDFA(b *testing.B) {
    rng := rand.New(rand.NewSource(1))
    n := 100000
    d := randomDFA(rng, n, 3, 0.5)
    noop := func(int) {}
    noop2 := func(int, int) {}
    b.Run("general", func(b *testing.B) {
        b.ReportAllocs()
        for i := 0; i < b.N; i++ {
            partition.RefineKeyAsync(noop, noop2, ints(n), d.keyFor(), 1, nil)
        }
    })
    b.Run("int", func(b *testing.B) {
        b.ReportAllocs()
        for i := 0; i < b.N; i++ {
            partition.RefineKeyAsyncInt(noop, noop2, n, d.keyFor(), 1, nil)
        }
    })
}
