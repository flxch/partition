package partition

// White-box tests of the per-worker scratch space: the in-place partition of a
// block's members, the block slabs, and what is dropped when a scratch goes
// back into the pool.

import (
	"math/rand"
	"reflect"
	"testing"
)

func TestScratchPartition(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	var sc scratch // reused for all rounds, like a worker's scratch
	for round := 0; round < 300; round++ {
		m := 1 + rng.Intn(200)
		ng := 1 + rng.Intn(7)
		members := rng.Perm(10 * m)[:m] // distinct values in a random order
		gid := make([]int32, m)
		for j := range gid {
			gid[j] = int32(rng.Intn(ng))
		}
		orig := append([]int(nil), members...)

		groups := sc.partition(members, gid, ng)
		if len(groups) != ng {
			t.Fatalf("round %d: %d groups, want %d", round, len(groups), ng)
		}
		var concat []int
		for g := 0; g < ng; g++ {
			// Stable: the members of group g in their original order.
			var want []int
			for j, x := range orig {
				if int(gid[j]) == g {
					want = append(want, x)
				}
			}
			if len(groups[g]) != len(want) || (len(want) > 0 && !reflect.DeepEqual(groups[g], want)) {
				t.Fatalf("round %d group %d: got %v want %v", round, g, groups[g], want)
			}
			// Capacity is limited, so an append cannot overwrite a neighbor.
			if cap(groups[g]) != len(groups[g]) {
				t.Fatalf("round %d group %d: cap %d != len %d", round, g, cap(groups[g]), len(groups[g]))
			}
			concat = append(concat, groups[g]...)
		}
		if len(concat) != m || (m > 0 && !reflect.DeepEqual(concat, members)) {
			t.Fatalf("round %d: groups are not contiguous in members", round)
		}
	}
}

func TestScratchPartitionAppendDoesNotAlias(t *testing.T) {
	var sc scratch
	members := []int{10, 11, 12, 13, 14, 15}
	gid := []int32{0, 1, 0, 1, 0, 1}
	groups := sc.partition(members, gid, 2) // [10 12 14] [11 13 15]
	_ = append(groups[0], -1)               // must reallocate, not write into groups[1]
	if groups[1][0] != 11 || members[3] != 11 {
		t.Fatalf("append wrote into the neighboring group: %v", members)
	}
}

func TestScratchNewBlock(t *testing.T) {
	var sc scratch
	seen := map[*pblock]bool{}
	for i := 0; i < 3*slabSize+5; i++ {
		b := sc.newBlock()
		if seen[b] {
			t.Fatal("newBlock returned a block twice")
		}
		seen[b] = true
		if b.members != nil || b.parent != nil || b.iter.Load() != 0 || b.size.Load() != 0 || b.id != 0 || b.born != 0 {
			t.Fatal("blocks from a slab must be zero")
		}
	}
}

// A scratch that goes back into the pool must not keep a finished partition
// alive: neither its blocks (slab, created) nor its member arrays (groups).
func TestPutScratchDropsReferences(t *testing.T) {
	sc := new(scratch)
	sc.newBlock() // allocates a slab
	sc.created = append(sc.created, &pblock{}, &pblock{})
	sc.groups = append(sc.groups, []int{1, 2}, []int{3})
	sc.gid = make([]int32, 10) // small buffers may stay

	putScratch(sc)

	if sc.slab != nil {
		t.Fatal("the slab must be dropped")
	}
	for i, b := range sc.created[:cap(sc.created)] {
		if b != nil {
			t.Fatalf("created[%d] still references a block", i)
		}
	}
	for i, g := range sc.groups[:cap(sc.groups)] {
		if g != nil {
			t.Fatalf("groups[%d] still references a member array", i)
		}
	}
}

func TestGidForReusesBuffer(t *testing.T) {
	var sc scratch
	a := sc.gidFor(100)
	b := sc.gidFor(40)
	if len(a) != 100 || len(b) != 40 || &a[0] != &b[0] {
		t.Fatal("a smaller request must reuse the buffer")
	}
	if c := sc.gidFor(500); len(c) != 500 {
		t.Fatal("a larger request must grow the buffer")
	}
}
