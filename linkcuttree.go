package partition

import (
    "errors"
)


// TODO: Check what are really errors, what are oks, and what are panics.
var (
    ErrInvalidNode  = errors.New("partition.LinkCutTree: unknown node")
    ErrDuplicateID  = errors.New("partition.LinkCutTree: duplicate node")
    ErrSameTree     = errors.New("partition.LinkCutTree: nodes are already in the same tree")
    ErrRootNoParent = errors.New("partition.LinkCutTree: node is a root and has no parent")
)


// LinkCutTree maintains a dynamic collection of trees keyed by comparable
// values of type T.
// TODO: Should we distinguish between key and value types?
type LinkCutTree[T comparable] struct {
    nodes map[T]*node[T]
    // TODO: Could have a second field index []int and a fast-path for the type
    // int.
}


type node[T comparable] struct {
    val    T
    left   *node[T]
    right  *node[T]
    parent *node[T]
    rev    bool
}


// New creates an empty dynamic tree collection for comparable elements of type T.
func NewLinkCutTree[T comparable]() *LinkCutTree[T] {
    return &LinkCutTree[T]{
        nodes: make(map[T]*node[T]),
    }
}

// Add inserts a new isolated node with val into the tree collection.
// It returns ErrDuplicateID if an equal value already exists.
func (t *LinkCutTree[T]) Add(val T) error {
    if _, exists := t.nodes[val]; exists {
        return ErrDuplicateID
    }
    t.nodes[val] = &node[T]{val: val}
    return nil
}

// Has reports whether val exists in the tree collection.
func (t *LinkCutTree[T]) Has(val T) bool {
    _, exists := t.nodes[val]
    return exists
}

// Remove detaches val from its tree and deletes it from the collection.
func (t *LinkCutTree[T]) Remove(val T) error {
    n, exists := t.nodes[val]
    if !exists {
        return ErrInvalidNode
    }

    // Make n the root of its represented tree, then clear its auxiliary links.
    t.expose(n)
    n.rev = !n.rev
    push(n)
    t.expose(n)
    push(n)

    if n.left != nil {
        n.left.parent = nil
        n.left = nil
    }
    if n.right != nil {
        n.right.parent = nil
        n.right = nil
    }
    n.parent = nil

    delete(t.nodes, val)
    return nil
}

// Len returns the number of nodes currently in the tree collection.
func (t *LinkCutTree[T]) Len() int {
    return len(t.nodes)
}

// Connected reports whether u and v belong to the same represented tree.
func (t *LinkCutTree[T]) Connected(u, v T) bool {
    nu, okU := t.nodes[u]
    nv, okV := t.nodes[v]
    if !okU || !okV {
        return false
    }
    if nu == nv {
        return true
    }
    return t.findRootNode(nu) == t.findRootNode(nv)
}

// FindRoot returns the root element of the represented tree containing u.
func (t *LinkCutTree[T]) FindRoot(u T) (T, bool) {
    nu, exists := t.nodes[u]
    if !exists {
        var zero T
        return zero, false
    }
    return t.findRootNode(nu).val, true
}

// MakeRoot re-roots the represented tree containing u so that u becomes the root.
func (t *LinkCutTree[T]) MakeRoot(u T) error {
    nu, exists := t.nodes[u]
    if !exists {
        return ErrInvalidNode
    }
    t.expose(nu)
    nu.rev = !nu.rev
    push(nu)
    return nil
}

// Link attaches child as a child of parent in the represented trees.
func (t *LinkCutTree[T]) Link(child, parent T) error {
    nc, okC := t.nodes[child]
    np, okP := t.nodes[parent]
    if !okC || !okP {
        return ErrInvalidNode
    }
    if err := t.MakeRoot(child); err != nil {
        return err
    }
    t.expose(np)
    if t.findRootNode(np) == nc {
        return ErrSameTree
    }
    if err := t.MakeRoot(child); err != nil {
        return err
    }
    t.expose(np)
    nc.parent = np
    t.expose(nc)
    return nil
}

// Cut removes the edge between u and its current parent in the represented tree.
func (t *LinkCutTree[T]) Cut(u T) error {
    nu, exists := t.nodes[u]
    if !exists {
        return ErrInvalidNode
    }
    t.expose(nu)
    push(nu)
    if nu.left == nil {
        return ErrRootNoParent
    }
    leftChild := nu.left
    nu.left = nil
    leftChild.parent = nil
    return nil
}

// LCA returns the lowest common ancestor of u and v when both share the same
// represented tree.
func (t *LinkCutTree[T]) LCA(u, v T) (T, bool) {
    nu, okU := t.nodes[u]
    nv, okV := t.nodes[v]
    if !okU || !okV {
        var zero T
        return zero, false
    }
    if nu == nv {
        t.expose(nu)
        return u, true
    }
    t.expose(nu)
    lca := t.expose(nv)
    if t.findRootNode(nu) != t.findRootNode(nv) {
        var zero T
        return zero, false
    }
    return lca.val, true
}

func (t *LinkCutTree[T]) findRootNode(u *node[T]) *node[T] {
    t.expose(u)
    curr := u
    push(curr)
    for curr.left != nil {
        curr = curr.left
        push(curr)
    }
    t.splay(curr)
    return curr
}

func (t *LinkCutTree[T]) expose(u *node[T]) *node[T] {
    var last *node[T]
    for curr := u; curr != nil; curr = curr.parent {
        t.splay(curr)
        curr.right = last
        if last != nil {
            last.parent = curr
        }
        last = curr
    }
    t.splay(u)
    return last
}

func (t *LinkCutTree[T]) splay(x *node[T]) {
    if x == nil {
        return
    }

    var stack []*node[T]
    for curr := x; ; curr = curr.parent {
        stack = append(stack, curr)
        if isAuxRoot(curr) {
            break
        }
    }
    for i := len(stack) - 1; i >= 0; i-- {
        push(stack[i])
    }

    for !isAuxRoot(x) {
        p := x.parent
        if isAuxRoot(p) {
            t.rotate(x)
        } else {
            g := p.parent
            if (x == p.left) == (p == g.left) {
                t.rotate(p)
                t.rotate(x)
            } else {
                t.rotate(x)
                t.rotate(x)
            }
        }
    }
}

func (t *LinkCutTree[T]) rotate(x *node[T]) {
    p := x.parent
    if p == nil {
        return
    }
    g := p.parent
    wasAuxRoot := isAuxRoot(p)

    if x == p.left {
        b := x.right
        x.right = p
        p.left = b
        if b != nil {
            b.parent = p
        }
    } else if x == p.right {
        b := x.left
        x.left = p
        p.right = b
        if b != nil {
            b.parent = p
        }
    } else {
        return
    }

    x.parent = g
    if !wasAuxRoot && g != nil {
        if p == g.left {
            g.left = x
        } else if p == g.right {
            g.right = x
        }
    }
    p.parent = x
}

func isAuxRoot[T comparable](x *node[T]) bool {
    if x == nil || x.parent == nil {
        return true
    }
    return x.parent.left != x && x.parent.right != x
}

func push[T comparable](x *node[T]) {
    if x == nil || !x.rev {
        return
    }
    x.left, x.right = x.right, x.left
    if x.left != nil {
        x.left.rev = !x.left.rev
    }
    if x.right != nil {
        x.right.rev = !x.right.rev
    }
    x.rev = false
}
