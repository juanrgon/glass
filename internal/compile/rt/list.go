package rt

import (
	"sort"
	"strings"
)

// List is a Glass list. Lists are values: changing one never changes a
// copy. The compiler calls Share whenever a list is copied into a second
// place, and every change first makes its own copy of shared data. A list
// that was never shared is changed in place, so building a list with push
// in a loop stays fast.
type List[T any] struct{ p *listData[T] }

type listData[T any] struct {
	items  []T
	shared bool
}

// ListOf builds a list that owns items.
func ListOf[T any](items ...T) List[T] {
	if len(items) == 0 {
		return List[T]{}
	}
	return List[T]{&listData[T]{items: items}}
}

// Items returns the items for reading. Callers must not change them.
func (l List[T]) Items() []T {
	if l.p == nil {
		return nil
	}
	return l.p.items
}

// Len is the number of items.
func (l List[T]) Len() int64 {
	if l.p == nil {
		return 0
	}
	return int64(len(l.p.items))
}

// Share marks a list as copied, so the next change makes its own copy.
func Share[T any](l List[T]) List[T] {
	if l.p != nil {
		l.p.shared = true
	}
	return l
}

// own makes sure l is the only holder of its items. sh shares the items
// themselves when they hold lists, because a fresh copy of the outer list
// points at the same inner ones.
func own[T any](l *List[T], sh func(T)) {
	if l.p == nil {
		l.p = &listData[T]{}
		return
	}
	if !l.p.shared {
		return
	}
	items := make([]T, len(l.p.items), len(l.p.items)+1)
	copy(items, l.p.items)
	if sh != nil {
		for _, x := range items {
			sh(x)
		}
	}
	l.p = &listData[T]{items: items}
}

func outOfRange(i, n int64, pos int32) {
	Fail(pos, nil, "index %d is out of range for a list of length %d", i, n)
}

// Get returns item i.
func Get[T any](l List[T], i int64, pos int32) T {
	n := l.Len()
	if i < 0 || i >= n {
		outOfRange(i, n, pos)
	}
	return l.p.items[i]
}

// At returns a pointer to item i, for changing it in place.
func At[T any](l *List[T], i int64, sh func(T), pos int32) *T {
	n := l.Len()
	if i < 0 || i >= n {
		outOfRange(i, n, pos)
	}
	own(l, sh)
	return &l.p.items[i]
}

// Push adds v to the end of l.
func Push[T any](l *List[T], v T, sh func(T)) Unit {
	own(l, sh)
	l.p.items = append(l.p.items, v)
	return Unit{}
}

// Insert puts v at position i, moving later items along.
func Insert[T any](l *List[T], i int64, v T, sh func(T), pos int32) Unit {
	n := l.Len()
	if i < 0 || i > n {
		Fail(pos, nil, "insert position %d is out of range for a list of length %d", i, n)
	}
	own(l, sh)
	var zero T
	l.p.items = append(l.p.items, zero)
	copy(l.p.items[i+1:], l.p.items[i:])
	l.p.items[i] = v
	return Unit{}
}

// RemoveAt removes item i and returns it.
func RemoveAt[T any](l *List[T], i int64, sh func(T), pos int32) T {
	n := l.Len()
	if i < 0 || i >= n {
		outOfRange(i, n, pos)
	}
	own(l, sh)
	v := l.p.items[i]
	copy(l.p.items[i:], l.p.items[i+1:])
	var zero T
	l.p.items[n-1] = zero
	l.p.items = l.p.items[:n-1]
	return v
}

// Concat joins two lists into a new one.
func Concat[T any](a, b List[T], sh func(T)) List[T] {
	items := make([]T, 0, a.Len()+b.Len())
	items = append(append(items, a.Items()...), b.Items()...)
	if sh != nil {
		for _, x := range items {
			sh(x)
		}
	}
	return ListOf(items...)
}

// SliceList returns items lo up to but not including hi, as a new list.
func SliceList[T any](l List[T], lo, hi int64, sh func(T), pos int32) List[T] {
	n := l.Len()
	if lo < 0 || hi > n || lo > hi {
		Fail(pos, nil, "slice %d..%d is out of range for a list of length %d", lo, hi, n)
	}
	items := make([]T, hi-lo)
	copy(items, l.Items()[lo:hi])
	if sh != nil {
		for _, x := range items {
			sh(x)
		}
	}
	return ListOf(items...)
}

// Reverse returns the items in the opposite order.
func Reverse[T any](l List[T], sh func(T)) List[T] {
	src := l.Items()
	items := make([]T, len(src))
	for i, v := range src {
		items[len(src)-1-i] = v
		if sh != nil {
			sh(v)
		}
	}
	return ListOf(items...)
}

// MapList applies f to each item.
func MapList[A, B any](l List[A], f func(int32, A) B, pos int32) List[B] {
	src := l.Items()
	items := make([]B, len(src))
	for i, v := range src {
		items[i] = f(pos, v)
	}
	return ListOf(items...)
}

// Filter keeps the items where keep is true.
func Filter[T any](l List[T], keep func(int32, T) bool, sh func(T), pos int32) List[T] {
	var items []T
	for _, v := range l.Items() {
		if keep(pos, v) {
			if sh != nil {
				sh(v)
			}
			items = append(items, v)
		}
	}
	return ListOf(items...)
}

// Fold combines the items into one value.
func Fold[T, A any](l List[T], acc A, f func(int32, A, T) A, pos int32) A {
	for _, v := range l.Items() {
		acc = f(pos, acc, v)
	}
	return acc
}

// Any reports whether f is true for some item.
func Any[T any](l List[T], f func(int32, T) bool, pos int32) bool {
	for _, v := range l.Items() {
		if f(pos, v) {
			return true
		}
	}
	return false
}

// All reports whether f is true for every item.
func All[T any](l List[T], f func(int32, T) bool, pos int32) bool {
	for _, v := range l.Items() {
		if !f(pos, v) {
			return false
		}
	}
	return true
}

// Find returns the first item where f is true.
func Find[T any](l List[T], f func(int32, T) bool, pos int32) (T, bool) {
	for _, v := range l.Items() {
		if f(pos, v) {
			return v, true
		}
	}
	var zero T
	return zero, false
}

// IndexWhere returns the position of the first item where f is true.
func IndexWhere[T any](l List[T], f func(int32, T) bool, pos int32) (int64, bool) {
	for i, v := range l.Items() {
		if f(pos, v) {
			return int64(i), true
		}
	}
	return 0, false
}

// Contains reports whether l has an item equal to x.
func Contains[T any](l List[T], x T, eq func(T, T) bool) bool {
	for _, v := range l.Items() {
		if eq(v, x) {
			return true
		}
	}
	return false
}

// IndexOfList returns the position of the first item equal to x.
func IndexOfList[T any](l List[T], x T, eq func(T, T) bool) (int64, bool) {
	for i, v := range l.Items() {
		if eq(v, x) {
			return int64(i), true
		}
	}
	return 0, false
}

// Unique returns the items without repeats, keeping the first of each.
func Unique[T any](l List[T], eq func(T, T) bool, sh func(T)) List[T] {
	var items []T
	for _, v := range l.Items() {
		seen := false
		for _, u := range items {
			if eq(u, v) {
				seen = true
				break
			}
		}
		if !seen {
			items = append(items, v)
		}
	}
	if sh != nil {
		for _, x := range items {
			sh(x)
		}
	}
	return ListOf(items...)
}

// Flatten joins a list of lists into one list.
func Flatten[T any](l List[List[T]], sh func(T)) List[T] {
	var items []T
	for _, inner := range l.Items() {
		items = append(items, inner.Items()...)
	}
	if sh != nil {
		for _, x := range items {
			sh(x)
		}
	}
	return ListOf(items...)
}

// Pop removes the last item and returns it, or reports false when l is
// empty.
func Pop[T any](l *List[T], sh func(T)) (T, bool) {
	n := l.Len()
	if n == 0 {
		var zero T
		return zero, false
	}
	own(l, sh)
	v := l.p.items[n-1]
	var zero T
	l.p.items[n-1] = zero
	l.p.items = l.p.items[:n-1]
	return v, true
}

// Equal compares two lists item by item.
func Equal[T any](a, b List[T], eq func(T, T) bool) bool {
	x, y := a.Items(), b.Items()
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if !eq(x[i], y[i]) {
			return false
		}
	}
	return true
}

// ReprList prints a list.
func ReprList[T any](l List[T], repr func(T) string) string {
	var sb strings.Builder
	sb.WriteByte('[')
	for i, v := range l.Items() {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(repr(v))
	}
	sb.WriteByte(']')
	return sb.String()
}

// SumI adds up Ints.
func SumI(l List[int64], pos int32) int64 {
	var n int64
	for _, v := range l.Items() {
		n = AddI(n, v, pos)
	}
	return n
}

// SumD adds up Decs.
func SumD(l List[Dec]) Dec {
	var r Dec
	for _, v := range l.Items() {
		r = AddD(r, v)
	}
	return r
}

// Sort sorts a list in place, keeping the order of equal items.
func Sort[T any](l *List[T], less func(T, T) bool, sh func(T)) Unit {
	own(l, sh)
	sort.SliceStable(l.p.items, func(i, j int) bool { return less(l.p.items[i], l.p.items[j]) })
	return Unit{}
}

// SortBy sorts a list in place by a key, keeping the order of ties.
func SortBy[T, K any](l *List[T], key func(int32, T) K, less func(K, K) bool, sh func(T), pos int32) Unit {
	own(l, sh)
	items := l.p.items
	keys := make([]K, len(items))
	for i, v := range items {
		keys[i] = key(pos, v)
	}
	idx := make([]int, len(items))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return less(keys[idx[i]], keys[idx[j]]) })
	sorted := make([]T, len(items))
	for i, k := range idx {
		sorted[i] = items[k]
	}
	copy(items, sorted)
	return Unit{}
}

// RangeList returns lo, lo+1, ... up to but not including hi.
func RangeList(lo, hi int64) List[int64] {
	if hi <= lo {
		return List[int64]{}
	}
	items := make([]int64, hi-lo)
	for i := range items {
		items[i] = lo + int64(i)
	}
	return ListOf(items...)
}

// Fill returns a list of n copies of v.
func Fill[T any](n int64, v T, sh func(T), pos int32) List[T] {
	if n < 0 {
		Fail(pos, nil, "fill needs a count of 0 or more, not %d", n)
	}
	items := make([]T, n)
	for i := range items {
		items[i] = v
	}
	if sh != nil && n > 1 {
		sh(v)
	}
	return ListOf(items...)
}
