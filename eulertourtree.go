package partition

import (
    "fmt"
    "github.com/flxch/container/tree"
)


// Visit represents a visit to a node in the Euler tour.
type Visit[T comparable] struct {
    // The element/node being visited.
    Node  T
    // The undirected or directed edge this visit corresponds to (or [node,
    // node] for singleton nodes).
    Edge  [2]T
    // Unique sequential index defining the order in the Euler tour.
    Index int
}

// Compare implements ordering for Visit, required by tree.Tree.
func (v Visit[T]) Compare(other Visit[T]) int {
    if v.Index < other.Index {
        return -1
    }
    if v.Index > other.Index {
        return 1
    }
    return 0
}


// EulerTourTree represents a generic Euler tour tree data structure for elements of
// any comparable type T. It maintains a forest of trees supporting dynamic edge
// insertions (Link), edge deletions (Cut), connectivity queries (Equivalent),
// and block/component queries (Root, Block, Blocks) efficiently.
type EulerTourTree[T comparable] struct {
    // Underlying balanced binary search tree storing the Euler tour visits in
    // order.
    tour       *tree.Tree[Visit[T]]
    // Mapping from each element to all its visits in the tour.
    nodeVisits map[T][]Visit[T]
    // Mapping from a canonical edge key to its two corresponding directed
    // visits.
    edgeVisits map[[2]T][2]Visit[T]
    // Counter for assigning unique sequential visit indices
    nextIndex  int
    // Comparator function for elements of type T.
    less       func(T, T) bool
}

// neighbors yields all neighbors of curr (excluding parent) via fn.
func (ett *EulerTourTree[T]) neighbors(curr, parent T, fn func(neighbor T) bool) {
    for _, vis := range ett.nodeVisits[curr] {
        if vis.Edge[0] == vis.Edge[1] {
            continue
        }
        neighbor := vis.Edge[1]
        if neighbor == curr {
            neighbor = vis.Edge[0]
        }
        if neighbor != parent {
            if !fn(neighbor) {
                return
            }
        }
    }
}


// eulerTourMaxStack is the maximum stack depth for DFS traversals in
// EulerTourTree.  This limits the maximum depth of any tree in the forest. If a
// tree exceeds this depth, traversal will be incomplete. Increase this value if
// you expect deeper trees.
const eulerTourMaxStack = 128
type stack[T any] struct {
    data [eulerTourMaxStack]T
    top  int
}

func newStack[T any](first T) stack[T] {
    var s stack[T]
    s.push(first)
    return s
}

func (s *stack[T]) push(v T) {
    if s.top >= len(s.data) {
        panic("EulerTourTree: stack overflow")
    }
    s.data[s.top] = v
    s.top++
}

func (s *stack[T]) pop() (v T) {
    if s.top == 0 {
        panic("EulerTourTree: stack underflow")
    }
    s.top--
    return s.data[s.top]
}

// dfs traverses the tree/forest from start, calling visit(curr, parent) for
// each node.  If visit returns false, traversal does not recurse into that
// node's children.
func (ett *EulerTourTree[T]) dfs(start T, visit func(curr, parent T) bool) {
    type elem struct{
        curr   T
        parent T
    }

    stk := newStack(elem{start, start})
    for stk.top > 0 {
        item := stk.pop()
        if !visit(item.curr, item.parent) {
            continue
        }
        ett.neighbors(item.curr, item.parent, func(neigh T) bool {
            stk.push(elem{neigh, item.curr})
            return true
        })
    }
}


// NewEulerTourTree constructs a new EulerTourTree.  The 'less' function is a
// comparator for the base type T (e.g., string, int).  It is used for
// canonicalizing edge keys and comparing elements of type T.
func NewEulerTourTree[T comparable](less func(T, T) bool) *EulerTourTree[T] {
    return &EulerTourTree[T]{
        tour:       tree.New[Visit[T]](func(a, b Visit[T]) int { return a.Compare(b) }),
        nodeVisits: make(map[T][]Visit[T]),
        edgeVisits: make(map[[2]T][2]Visit[T]),
        less:       less,
    }
}

// EdgeKey returns a canonical representation for an undirected edge.
func (ett *EulerTourTree[T]) EdgeKey(a, b T) [2]T {
    if ett.less(a, b) {
        return [2]T{a, b}
    }
    return [2]T{b, a}
}

// AddNode adds a singleton node as a new tree in the forest.
func (ett *EulerTourTree[T]) AddNode(node T) {
    visit := Visit[T]{Node: node, Edge: [2]T{node, node}, Index: ett.nextIndex}
    ett.nextIndex++
    ett.tour.Insert(visit)
    ett.nodeVisits[node] = append(ett.nodeVisits[node], visit)
}

// Link merges the trees containing u and v by adding an edge (u, v).
func (ett *EulerTourTree[T]) Link(u, v T) error {
    if ett.Equivalent(u, v) {
        return fmt.Errorf("nodes %v and %v are already connected", u, v)
    }

    visitU := Visit[T]{Node: u, Edge: [2]T{u, v}, Index: ett.nextIndex}
    ett.nextIndex++
    visitV := Visit[T]{Node: v, Edge: [2]T{v, u}, Index: ett.nextIndex}
    ett.nextIndex++

    ett.tour.Insert(visitU)
    ett.tour.Insert(visitV)

    ett.nodeVisits[u] = append(ett.nodeVisits[u], visitU)
    ett.nodeVisits[v] = append(ett.nodeVisits[v], visitV)
    ett.edgeVisits[ett.EdgeKey(u, v)] = [2]Visit[T]{visitU, visitV}

    return nil
}

// Cut removes the edge between u and v, splitting the tree.
// TODO: rename Unlink, return bool (ok) instead of error
func (ett *EulerTourTree[T]) Cut(u, v T) error {
    edge := ett.EdgeKey(u, v)
    visits, ok := ett.edgeVisits[edge]
    if !ok {
        return fmt.Errorf("edge (%v, %v) not found", u, v)
    }
    visitU, visitV := visits[0], visits[1]

    ett.tour.Remove(visitU)
    ett.tour.Remove(visitV)
    ett.nodeVisits[visitU.Node] = removeVisit(ett.nodeVisits[visitU.Node], visitU)
    ett.nodeVisits[visitV.Node] = removeVisit(ett.nodeVisits[visitV.Node], visitV)
    delete(ett.edgeVisits, edge)

    return nil
}

// removeVisit removes a specific visit from a slice.
func removeVisit[T comparable](visits []Visit[T], target Visit[T]) []Visit[T] {
    for i, v := range visits {
        if v == target {
            return append(visits[:i], visits[i+1:]...)
        }
    }
    return visits
}

// Equivalent returns true if u and v are in the same block (tree).
func (ett *EulerTourTree[T]) Equivalent(u, v T) bool {
    if u == v {
        return true
    }
    visitsU := ett.nodeVisits[u]
    visitsV := ett.nodeVisits[v]
    if len(visitsU) == 0 || len(visitsV) == 0 {
        return false
    }
    found := false
    ett.dfs(u, func(curr, parent T) bool {
        if curr == v {
            found = true
            return false // stop traversal
        }
        return true
    })
    return found
}

// Root returns the root element of the block containing node.
// The root is defined as the node of the first visit in the tour for this block.
func (ett *EulerTourTree[T]) Root(node T) (T, error) {
    visits := ett.nodeVisits[node]
    if len(visits) == 0 {
        var zero T
        return zero, fmt.Errorf("node not found")
    }
    minIdx := -1
    var root T
    ett.dfs(node, func(curr, parent T) bool {
        for _, vis := range ett.nodeVisits[curr] {
            if minIdx == -1 || vis.Index < minIdx {
                minIdx = vis.Index
                root = vis.Node
            }
        }
        return true
    })
    if minIdx == -1 {
        var zero T
        return zero, fmt.Errorf("root not found")
    }
    return root, nil
}

// BlockElems returns a set of all nodes in the same block as node.
func (ett *EulerTourTree[T]) BlockElems(node T) map[T]struct{} {
    visits := ett.nodeVisits[node]
    if len(visits) == 0 {
        return nil
    }
    visited := make(map[T]struct{})
    ett.dfs(node, func(curr, parent T) bool {
        visited[curr] = struct{}{}
        return true
    })
    return visited
}

// Roots returns an iterator over the root elements of all blocks.
func (ett *EulerTourTree[T]) Roots() func(yield func(T) bool) {
    return func(yield func(T) bool) {
        seen := make(map[T]struct{}, len(ett.nodeVisits))
        for node := range ett.nodeVisits {
            if _, ok := seen[node]; ok {
                continue
            }
            minIdx := -1
            var root T
            ett.dfs(node, func(curr, parent T) bool {
                seen[curr] = struct{}{}
                for _, vis := range ett.nodeVisits[curr] {
                    if minIdx == -1 || vis.Index < minIdx {
                        minIdx = vis.Index
                        root = vis.Node
                    }
                }
                return true
            })
            if minIdx != -1 {
                if !yield(root) {
                    return
                }
            }
        }
    }
}

// Block returns an iterator over all elements in the block containing x.
func (ett *EulerTourTree[T]) Block(x T) func(yield func(T) bool) {
    return func(yield func(T) bool) {
        visits := ett.nodeVisits[x]
        if len(visits) == 0 {
            return
        }
        seen := make(map[T]struct{})
        stop := false
        ett.dfs(x, func(curr, parent T) bool {
            if _, ok := seen[curr]; ok {
                return false
            }
            seen[curr] = struct{}{}
            if !yield(curr) {
                stop = true
                return false
            }
            return true
        })
        if stop {
            return
        }
    }
}

// Blocks returns all blocks as slices of elements.
func (ett *EulerTourTree[T]) Blocks() [][]T {
    seen := make(map[T]struct{})
    blocks := [][]T{}
    for node := range ett.nodeVisits {
        if _, ok := seen[node]; ok {
            continue
        }
        block := ett.BlockElems(node)
        blk := make([]T, 0, len(block))
        for elem := range block {
            blk = append(blk, elem)
            seen[elem] = struct{}{}
        }
        blocks = append(blocks, blk)
    }
    return blocks
}

// RootElems returns a slice containing root elements for all blocks.
func (ett *EulerTourTree[T]) RootElems() []T {
    roots := []T{}
    ett.Roots()(func(r T) bool {
        roots = append(roots, r)
        return true
    })
    return roots
}
