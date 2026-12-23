package macroexpand

// nameInterner maps macro names to small IDs for one expansion. IDs let hide
// sets be sorted integer slices instead of per-token maps. The zero value is
// ready to use.
type nameInterner struct {
	ids   map[string]uint32
	names []string
}

func (n *nameInterner) intern(name string) uint32 {
	if id, ok := n.ids[name]; ok {
		return id
	}
	if n.ids == nil {
		n.ids = make(map[string]uint32)
	}
	id := uint32(len(n.names))
	n.names = append(n.names, name)
	n.ids[name] = id
	return id
}

func (n *nameInterner) lookup(name string) (uint32, bool) {
	id, ok := n.ids[name]
	return id, ok
}

// hideSet is an immutable sorted set of macro name IDs. The nil pointer is the
// empty set. Sets are produced only by hideSets, which interns equal sets so
// tokens share one allocation instead of carrying copied maps.
type hideSet struct {
	ids []uint32
}

// hideSets interns immutable hide sets for one expansion.
type hideSets struct {
	byKey map[string]*hideSet
}

func hideKey(ids []uint32) string {
	b := make([]byte, len(ids)*4)
	for i, id := range ids {
		j := i * 4
		b[j] = byte(id)
		b[j+1] = byte(id >> 8)
		b[j+2] = byte(id >> 16)
		b[j+3] = byte(id >> 24)
	}
	return string(b)
}

func (t *hideSets) intern(ids []uint32) *hideSet {
	if len(ids) == 0 {
		return nil
	}
	if t.byKey == nil {
		t.byKey = make(map[string]*hideSet)
	}
	key := hideKey(ids)
	if hs, ok := t.byKey[key]; ok {
		return hs
	}
	hs := &hideSet{ids: append([]uint32(nil), ids...)}
	t.byKey[key] = hs
	return hs
}

// add returns s with id added.
func (t *hideSets) add(s *hideSet, id uint32) *hideSet {
	if s == nil {
		return t.intern([]uint32{id})
	}
	lo, hi := 0, len(s.ids)
	for lo < hi {
		mid := (lo + hi) / 2
		if s.ids[mid] < id {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(s.ids) && s.ids[lo] == id {
		return s
	}
	ids := make([]uint32, len(s.ids)+1)
	copy(ids, s.ids[:lo])
	ids[lo] = id
	copy(ids[lo+1:], s.ids[lo:])
	return t.intern(ids)
}

// union returns s union other.
func (t *hideSets) union(s, other *hideSet) *hideSet {
	if s == nil {
		return other
	}
	if other == nil {
		return s
	}
	if s == other {
		return s
	}
	ids := make([]uint32, 0, len(s.ids)+len(other.ids))
	i, j := 0, 0
	for i < len(s.ids) && j < len(other.ids) {
		a, b := s.ids[i], other.ids[j]
		switch {
		case a < b:
			ids = append(ids, a)
			i++
		case b < a:
			ids = append(ids, b)
			j++
		default:
			ids = append(ids, a)
			i++
			j++
		}
	}
	ids = append(ids, s.ids[i:]...)
	ids = append(ids, other.ids[j:]...)
	if len(ids) == len(s.ids) {
		return s
	}
	if len(ids) == len(other.ids) {
		return other
	}
	return t.intern(ids)
}

// intersect returns s intersection other.
func (t *hideSets) intersect(s, other *hideSet) *hideSet {
	if s == nil || other == nil {
		return nil
	}
	if s == other {
		return s
	}
	limit := len(s.ids)
	if len(other.ids) < limit {
		limit = len(other.ids)
	}
	ids := make([]uint32, 0, limit)
	i, j := 0, 0
	for i < len(s.ids) && j < len(other.ids) {
		a, b := s.ids[i], other.ids[j]
		switch {
		case a < b:
			i++
		case b < a:
			j++
		default:
			ids = append(ids, a)
			i++
			j++
		}
	}
	if len(ids) == len(s.ids) {
		return s
	}
	if len(ids) == len(other.ids) {
		return other
	}
	return t.intern(ids)
}

func (s *hideSet) contains(id uint32) bool {
	if s == nil {
		return false
	}
	lo, hi := 0, len(s.ids)
	for lo < hi {
		mid := (lo + hi) / 2
		if s.ids[mid] < id {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo < len(s.ids) && s.ids[lo] == id
}
