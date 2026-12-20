package partition_test

import (
    "fmt"
    "math/rand"
    "testing"
    "github.com/flxch/partition"
)


func BenchmarkUnionFindIntSequentialUnion(b *testing.B) {
    n := 100000
    b.ReportAllocs()
    b.ResetTimer()

    for i := 0; i < b.N; i++ {
        uf := partition.NewUnionFindInt(n)
        for j := 0; j < n-1; j++ {
            uf.Union(j, j+1)
        }
    }
}

func BenchmarkUnionFindIntRandomUnionFind(b *testing.B) {
    n := 100000
    r := rand.New(rand.NewSource(42))
    ops := make([][2]int, n)
    for i := range ops {
        ops[i] = [2]int{r.Intn(n), r.Intn(n)}
    }

    b.ReportAllocs()
    b.ResetTimer()

    for i := 0; i < b.N; i++ {
        uf := partition.NewUnionFindInt(n)
        for _, op := range ops {
            uf.Union(op[0], op[1])
        }
        for _, op := range ops {
            uf.Find(op[0])
        }
    }
}

func BenchmarkUnionFindIntFindPathCompression(b *testing.B) {
    n := 100000
    uf := partition.NewUnionFindInt(n)
    for i := 0; i < n-1; i++ {
        uf.Union(i, i+1)
    }

    b.ReportAllocs()
    b.ResetTimer()

    for i := 0; i < b.N; i++ {
        _, _ = uf.Find(i % n)
    }
}

func BenchmarkUnionFindGenericStrings(b *testing.B) {
    n := 10000
    items := make([]string, n)
    for i := 0; i < n; i++ {
        items[i] = fmt.Sprintf("item_%d", i)
    }

    b.ReportAllocs()
    b.ResetTimer()

    for i := 0; i < b.N; i++ {
        uf := partition.NewUnionFind(items)
        for j := 0; j < n-1; j += 2 {
            uf.Union(items[j], items[j+1])
        }
    }
}

func BenchmarkUnionFindResetReuse(b *testing.B) {
    n := 100000
    uf := partition.NewUnionFindInt(n)

    b.ReportAllocs()
    b.ResetTimer()

    for i := 0; i < b.N; i++ {
        uf.Reset()
        for j := 0; j < n-1; j += 2 {
            uf.Union(j, j+1)
        }
    }
}
