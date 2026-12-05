package rt

import (
	"sort"
	"strings"
)

// Map is a Glass map. It keeps keys in the order they were first added,
// so programs print the same thing every run. Like List, it is a value:
// the compiler shares it on copy and changes make their own copy first.
type Map[K, V any] struct{ p *mapData[K, V] }

type mapData[K, V any] struct {
	keys   []K
	vals   []V
	live   []bool
	index  map[any]int
	dead   int
	shared bool
}

// MapOps holds the type-specific functions a map needs.
type MapOps[K, V any] struct {
	Hash   func(K) any // a comparable stand-in for the key
	ShareK func(K)
	ShareV func(V)
}

// Len is the number of entries.
func (m Map[K, V]) Len() int64 {
	if m.p == nil {
		return 0
	}
	return int64(len(m.p.keys) - m.p.dead)
}

// ShareMap marks a map as copied.
func ShareMap[K, V any](m Map[K, V]) Map[K, V] {
	if m.p != nil {
		m.p.shared = true
	}
	return m
}

func (m *Map[K, V]) own(ops *MapOps[K, V]) {
	if m.p == nil {
		m.p = &mapData[K, V]{index: map[any]int{}}
		return
	}
	if !m.p.shared && m.p.dead <= len(m.p.keys)/2+8 {
		return
	}
	n := &mapData[K, V]{index: make(map[any]int, len(m.p.keys)-m.p.dead)}
	for i, k := range m.p.keys {
		if !m.p.live[i] {
			continue
		}
		v := m.p.vals[i]
		if m.p.shared {
			if ops.ShareK != nil {
				ops.ShareK(k)
			}
			if ops.ShareV != nil {
				ops.ShareV(v)
			}
		}
		n.index[ops.Hash(k)] = len(n.keys)
		n.keys = append(n.keys, k)
		n.vals = append(n.vals, v)
		n.live = append(n.live, true)
	}
	m.p = n
}

// MapGet looks up a key.
func MapGet[K, V any](m Map[K, V], k K, ops *MapOps[K, V]) (V, bool) {
	if m.p != nil {
		if i, ok := m.p.index[ops.Hash(k)]; ok {
			return m.p.vals[i], true
		}
	}
	var zero V
	return zero, false
}

// MapHas reports whether a key is present.
func MapHas[K, V any](m Map[K, V], k K, ops *MapOps[K, V]) bool {
	_, ok := MapGet(m, k, ops)
	return ok
}

// MapPut sets the value for a key.
func MapPut[K, V any](m *Map[K, V], k K, v V, ops *MapOps[K, V]) Unit {
	m.own(ops)
	h := ops.Hash(k)
	if i, ok := m.p.index[h]; ok {
		m.p.vals[i] = v
		return Unit{}
	}
	m.p.index[h] = len(m.p.keys)
	m.p.keys = append(m.p.keys, k)
	m.p.vals = append(m.p.vals, v)
	m.p.live = append(m.p.live, true)
	return Unit{}
}

// MapRemove removes a key, if present.
func MapRemove[K, V any](m *Map[K, V], k K, ops *MapOps[K, V]) Unit {
	if m.p == nil {
		return Unit{}
	}
	h := ops.Hash(k)
	if _, ok := m.p.index[h]; !ok {
		return Unit{}
	}
	m.own(ops)
	i := m.p.index[h]
	delete(m.p.index, h)
	m.p.live[i] = false
	var zk K
	var zv V
	m.p.keys[i], m.p.vals[i] = zk, zv
	m.p.dead++
	return Unit{}
}

// MapOf builds a map from keys and values, later keys winning.
func MapOf[K, V any](ops *MapOps[K, V], keys []K, vals []V) Map[K, V] {
	var m Map[K, V]
	m.p = &mapData[K, V]{index: make(map[any]int, len(keys))}
	for i := range keys {
		MapPut(&m, keys[i], vals[i], ops)
	}
	return m
}

// MapKeys lists the keys in the order they were added.
func MapKeys[K, V any](m Map[K, V], sh func(K)) List[K] {
	if m.p == nil {
		return List[K]{}
	}
	out := make([]K, 0, m.Len())
	for i, k := range m.p.keys {
		if m.p.live[i] {
			if sh != nil {
				sh(k)
			}
			out = append(out, k)
		}
	}
	return ListOf(out...)
}

// MapValues lists the values in key order.
func MapValues[K, V any](m Map[K, V], sh func(V)) List[V] {
	if m.p == nil {
		return List[V]{}
	}
	out := make([]V, 0, m.Len())
	for i, v := range m.p.vals {
		if m.p.live[i] {
			if sh != nil {
				sh(v)
			}
			out = append(out, v)
		}
	}
	return ListOf(out...)
}

// MapEach calls f for every entry in key order.
func MapEach[K, V any](m Map[K, V], f func(K, V)) {
	if m.p == nil {
		return
	}
	for i, k := range m.p.keys {
		if m.p.live[i] {
			f(k, m.p.vals[i])
		}
	}
}

// MapEqual compares two maps. Order does not matter.
func MapEqual[K, V any](a, b Map[K, V], ops *MapOps[K, V], eq func(V, V) bool) bool {
	if a.Len() != b.Len() {
		return false
	}
	ok := true
	MapEach(a, func(k K, v V) {
		w, found := MapGet(b, k, ops)
		if !found || !eq(v, w) {
			ok = false
		}
	})
	return ok
}

// MapAt looks up a key that must be there, as m[k] does. show prints the
// key for the error message.
func MapAt[K, V any](m Map[K, V], k K, ops *MapOps[K, V], show func(K) string, pos int32) V {
	v, ok := MapGet(m, k, ops)
	if !ok {
		Fail(pos, nil, "key %s is not in this map; use get(m, k) when it may be missing", show(k))
	}
	return v
}

// KeyMap gives an exact string for a map, the same for equal maps no
// matter what order their keys were added in.
func KeyMap[K, V any](m Map[K, V], rk func(K) string, rv func(V) string) string {
	var parts []string
	MapEach(m, func(k K, v V) { parts = append(parts, rk(k)+": "+rv(v)) })
	sort.Strings(parts)
	return "[" + strings.Join(parts, ", ") + "]"
}

// ReprMap prints a map like ["a": 1, "b": 2].
func ReprMap[K, V any](m Map[K, V], rk func(K) string, rv func(V) string) string {
	if m.Len() == 0 {
		return "[:]"
	}
	var sb strings.Builder
	sb.WriteByte('[')
	first := true
	MapEach(m, func(k K, v V) {
		if !first {
			sb.WriteString(", ")
		}
		first = false
		sb.WriteString(rk(k) + ": " + rv(v))
	})
	sb.WriteByte(']')
	return sb.String()
}
