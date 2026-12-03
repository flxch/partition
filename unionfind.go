package partition

import (
    "slices"
)


// UnionFind represents a generic disjoint-set (union-find) data structure for
// elements of any comparable type T. It supports near-constant time operations
// for finding set representatives (roots), merging sets, checking set
// connectivity, and querying component sizes.
//
// Performance characteristics:
//   - Space complexity: O(N) where N is the number of elements tracked.
//   - Time complexity: Amortized O(α(N)) per Find/Union/Connected operation,
//     where α is the inverse Ackermann function (effectively O(1) in practice).
//
// Implementation details:
//   - Uses negative root encoding in an internal parent slice: parent[i] < 0
//     stores -size for root nodes, while parent[i] >= 0 stores the parent node
//     index.
//   - Employs union-by-size to balance trees.
//   - Employs full path compression during Find operations to flatten trees.
//   - Optimized fast path for contiguous integer elements 0..N-1 (zero map
//     overhead).
type UnionFind[T comparable] struct {
    // Negative value: block size; positive value: index to parent element.
    parent []int
    // The elements (listed in the slice).
    items  []T
    // The elements' indexes.
    index  map[T]int
    // Number of disjoint sets.
    count  int
}


// NewUnionFind creates and initializes a UnionFind structure containing the
// provided initial elements, each starting in its own singleton set.  Duplicate
// elements in elems are ignored.
func NewUnionFind[T comparable](elems ...T) *UnionFind[T] {
    u := &UnionFind[T]{
        parent: make([]int, 0, len(elems)),
        items:  make([]T, 0, len(elems)),
        index:  make(map[T]int, len(elems)),
    }
    for _, elem := range elems {
        u.Add(elem)
    }
    return u
}

// NewUnionFindInt creates a UnionFind structure optimized for contiguous
// integer elements 0 through n-1.  Note that for n <= 0, no elements are
// tracked.  Operations on this structure bypass map lookups for maximum
// performance.
func NewUnionFindInt(n int) *UnionFind[int] {
    u := &UnionFind[int]{index: nil}
    // u.index == nil signals fast path for T == int and the elements 0..n-1.
    if n > 0 {
        u.addInts(n - 1)
    }
    return u
}


// Len returns the total number of elements tracked by this UnionFind instance.
func (u *UnionFind[T]) Len() int {
    return len(u.parent)
}

// Count returns the current number of disjoint sets (connected components).
func (u *UnionFind[T]) Count() int {
    return u.count
}

// Size returns the number of elements in the block that contains x.
func (u *UnionFind[T]) Size(x T) int {
    if i := u.findIndex(x); i >= 0 {
        return -u.parent[u.findRootIndex(i)]
    }
    return 0
}


// Reset resets all elements to singleton sets without clearing tracked element
// identities.
func (u *UnionFind[T]) Reset() {
    for i := range u.parent {
        u.parent[i] = -1
    }
    u.count = len(u.parent)
}


// addInts extends the contiguous int range up to v.  addInts assumes that T is
// int, v >= len(u.item), n.index == nil, and u.items is []int{0,1,...,n-1}, for
// some n >=0.
func (u *UnionFind[T]) addInts(v int) {
    m, n := len(u.items), v - len(u.items) + 1
    u.items = slices.Grow(u.items, n)
    u.parent = slices.Grow(u.parent, n)
    for i := 0; i < n; i++ {
        u.items = append(u.items, any(m+i).(T))
        u.parent = append(u.parent, -1)
    }
    u.count += n
}

// populateIndexMap populates the index map if it was previously nil, i.e., when
// fast-path where T is int and u.items is []int{0,1,...,n-1}, for some n >= 0.
func (u *UnionFind[T]) populateIndexMap() {
    u.index = make(map[T]int, len(u.items))
    for i, item := range u.items {
        u.index[item] = i
    }
}


// getOrAddIndex returns the internal index for element x, adding it as a
// singleton if missing.
func (u *UnionFind[T]) getOrAddIndex(x T) int {
    if u.index == nil {
        v, ok := any(x).(int)
        if !ok {
            panic("elements have no indices")
        }
        if v >= len(u.parent) {
            u.addInts(v)
            return v
        } else if v >= 0 {
            return v
        }
        // If v is negative, switch to index mapping.
        u.populateIndexMap()
    } else if idx, found := u.index[x]; found {
        return idx
    }

    idx := len(u.parent)
    u.index[x] = idx
    u.items = append(u.items, x)
    u.parent = append(u.parent, -1)
    u.count++
    return idx
}

// findIndex returns the internal index for element x, or -1 if x is not
// tracked.
func (u *UnionFind[T]) findIndex(x T) int {
    if u.index == nil {
        v, ok := any(x).(int)
        if !ok {
            panic("elements have no indices")
        }
        if v >= 0 && v < len(u.parent) {
            return v
        }
        return -1
    }
    if idx, found := u.index[x]; found {
        return idx
    }
    return -1
}

// findRootIndex returns the root index of internal node index i, performing
// path compression.
func (u *UnionFind[T]) findRootIndex(i int) int {
    root := i
    for u.parent[root] >= 0 {
        root = u.parent[root]
    }
    // Path compression pass: point directly to root.
    curr := i
    for curr != root {
        next := u.parent[curr]
        u.parent[curr] = root
        curr = next
    }
    return root
}


// Find returns the root element for the set containing x and the number of
// elements in the block that contains x.  If x is not tracked by this UnionFind
// instance, Find returns the zero value of T and 0.
func (u *UnionFind[T]) Find(x T) (T, int) {
    if i := u.findIndex(x); i >= 0 {
        r := u.findRootIndex(i)
        return u.items[r], -u.parent[r]
    }
    var zero T
    return zero, 0
}

// Add adds element x as a new singleton set if it is not already tracked.
// Returns true if x was newly added, or false if x was already present.
func (u *UnionFind[T]) Add(x T) bool {
    if u.index == nil {
        v, ok := any(x).(int)
        if !ok {
            panic("elements have no indices")
        }
        if v >= len(u.parent) {
            // Extend contiguous int range.
            u.addInts(v)
            return true
        } else if v >= 0 {
            // Already present in contiguous int range.
            return false
        }
        // If v is negative, switch to index mapping.
        u.populateIndexMap()
    } else if _, found := u.index[x]; found {
        return false
    }

    // Add and index new element. It forms a new singleton block.
    u.index[x] = len(u.parent)
    u.items = append(u.items, x)
    u.parent = append(u.parent, -1)
    u.count++
    return true
}

// Union merges the set containing x with the set containing y using
// union-by-size.  If either x or y is not already tracked, it is automatically
// added as a new singleton set.  Returns true if x and y were in different sets
// and have been merged, or false if they were already in the same set.
func (u *UnionFind[T]) Union(x, y T) bool {
    rx := u.findRootIndex(u.getOrAddIndex(x))
    ry := u.findRootIndex(u.getOrAddIndex(y))
    if rx == ry {
        return false
    }

    // Union by size: attach smaller tree under larger tree.  u.parent[root]
    // stores -size, so a more negative value means larger size.
    if u.parent[rx] > u.parent[ry] {
        rx, ry = ry, rx
    }
    u.parent[rx] += u.parent[ry]
    u.parent[ry] = rx
    u.count--
    return true
}


// Equivalent returns true if the elements x and y belong to the same block.  If
// x and y are in different blocks, Equivalent returns false. Equivalent also
// returns false when neither x nor y is tracked by this UnionFind instance u.
func (u *UnionFind[T]) Equivalent(x, y T) bool {
    ix := u.findIndex(x)
    if ix < 0 {
        return false
    }
    iy := u.findIndex(y)
    if iy < 0 {
        return false
    }
    return u.findRootIndex(ix) == u.findRootIndex(iy)
}


// Elems returns the elements over which the partition is defined, i.e., the
// union of all blocks.
func (u *UnionFind[T]) Elems() []T {
    return u.items
}

// RootElems returns a slice containing root elements for all disjoint sets.
func (u *UnionFind[T]) RootElems() []T {
    roots := make([]T, 0, u.Count())
    for i, p := range u.parent {
        if p < 0 {
            roots = append(roots, u.items[i])
        }
    }
    return roots
}

// Blocks returns all disjoint sets as slices of elements of type T.  There is
// no guarantee on the order of the blocks and the order of the elements in a
// block.
func (u *UnionFind[T]) Blocks() [][]T {
    res := make([][]T, 0, u.Count())
    idx := make(map[T]int, u.Count())
    u.Apply(func(x T) bool { _, ok := idx[x]; return ok },
        func(x, y T) {
            if x == y {
                // y is the block's root. Memorize that the block's root was
                // visited and add it to the slice.  r is the index at which the
                // block's slice is stored in res.
                idx[x] = len(res)
                res = append(res, append(make([]T, 0, u.Size(x)), x))
            } else {
                // Add block element to the slice.
                r := idx[x]
                res[r] = append(res[r], y)
            }
        })
    return res
}

// Apply executes the function apply function for each element in a block.  Its
// first argument is the block's root and the second argument the element.  The
// apply function is called for the block's root (first and second argument)
// before it is called for the other block elements.  The function visited must
// return true iff apply was already called for a block's root.  There is no
// guarantee on the order of the elements, except that a block's root is visited
// first.
func (u *UnionFind[T]) Apply(visited func(T) bool, apply func(T, T)) {
    if visited == nil && apply == nil {
        // Special case: nothing to do.
        return
    }
    if apply == nil {
        // Special case: We call visited for each root element.  Note that
        // visited might have side effects.
        for i := 0; i < len(u.parent); i++ {
            if r := u.findRootIndex(i); i == r {
                visited(u.items[i])
            }
        }
        return
    }
    if visited == nil {
        // Special case: First call apply for all root elements. Then run again
        // through the elements and call apply for the non-root elements.
        for i := 0; i < len(u.parent); i++ {
            if i == u.findRootIndex(i) {
                apply(u.items[i], u.items[i])
            }
        }
        for i := 0; i < len(u.parent); i++ {
            if r := u.findRootIndex(i); i != r {
                apply(u.items[r], u.items[i])
            }
        }
        return
    }

    for i := 0; i < len(u.parent); i++ {
        r := u.findRootIndex(i)
        if !visited(u.items[r]) {
            // Apply apply first to the block's root if not already done
            // previously.
            apply(u.items[r], u.items[r])
        }
        if i != r {
            // The element at index i is not the block's root.  Apply apply.
            apply(u.items[r], u.items[i])
        }
    }
}


// Iterators

// Roots returns an iterator over the root elements of the blocks.  There is no
// guarantee on the order of the elements.
func (u *UnionFind[T]) Roots() func(yield func(T) bool) {
    return func(yield func(T) bool) {
        for i, p := range u.parent {
            if p < 0 {
                if !yield(u.items[i]) {
                    return
                }
            }
        }
    }
}

// Block returns an iterator over all elements in the block containing x.  There
// is no guarante on the order of the elements.  If x is not tracked, the
// iterator yields nothing.
func (u *UnionFind[T]) Block(x T) func(yield func(T) bool) {
    return func(yield func(T) bool) {
        i := u.findIndex(x)
        if i < 0 {
            return
        }
        root := u.findRootIndex(i)
        for j := 0; j < len(u.parent); j++ {
            if u.findRootIndex(j) == root {
                if !yield(u.items[j]) {
                    return
                }
            }
        }
    }
}

