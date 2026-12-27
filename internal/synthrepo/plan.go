package synthrepo

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
)

const (
	defaultBigFiles = 4
	bigMinBytes     = 1 << 20
	bigMaxBytes     = 3 << 20
	bigTargetSlack  = 8 << 10
)

type headerKind int

const (
	headerModule headerKind = iota + 1
	headerCommon
	headerGen
)

type macroDef struct {
	name  string
	value int
	fn    bool
}

type typeDef struct {
	kind  string
	tag   string
	alias string
}

type funcDecl struct {
	name string
	mod  int
}

type headerDef struct {
	kind           headerKind
	path           string
	guard          string
	identPrefix    string
	macroPrefix    string
	macros         []macroDef
	types          []typeDef
	includes       []*headerDef
	systemIncludes []string
	funcDecls      []funcDecl
}

type sourceDef struct {
	path           string
	mod            int
	seq            int
	funcs          []string
	moduleIncludes []*headerDef
	commonIncludes []*headerDef
	genInclude     *headerDef
}

type moduleDef struct {
	index   int
	dir     string
	headers []*headerDef
	sources []*sourceDef
}

type bigDef struct {
	path        string
	index       int
	targetBytes int
}

type counts struct {
	files         int
	cTotal        int
	hTotal        int
	normalSources int
	big           int
	gen           int
	common        int
	moduleHeaders int
	modularTotal  int
}

type plan struct {
	counts        counts
	seed          uint64
	modules       []*moduleDef
	commonHeaders []*headerDef
	genHeaders    []*headerDef
	moduleHeaders []*headerDef
	sources       []*sourceDef
	bigs          []*bigDef
	dirs          []string
}

func newRand(seed uint64) *rand.Rand {
	var key [32]byte
	x := seed
	for i := 0; i < 4; i++ {
		x += 0x9e3779b97f4a7c15
		z := x
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z = z ^ (z >> 31)
		binary.LittleEndian.PutUint64(key[i*8:], z)
	}
	return rand.New(rand.NewChaCha8(key))
}

func computeCounts(n int) (counts, error) {
	if n < MinFiles {
		return counts{}, fmt.Errorf("files must be at least %d", MinFiles)
	}
	cs := counts{files: n}
	cs.big = defaultBigFiles
	if n < 40 {
		cs.big = n / 8
		if cs.big < 1 {
			cs.big = 1
		}
	}
	cs.cTotal = n * 55 / 100
	if cs.cTotal < cs.big+1 {
		cs.cTotal = cs.big + 1
	}
	if cs.cTotal > n-1 {
		cs.cTotal = n - 1
	}
	cs.hTotal = n - cs.cTotal
	cs.normalSources = cs.cTotal - cs.big
	if cs.normalSources < 1 {
		return counts{}, errors.New("file budget is too small for the requested layout")
	}
	cs.gen = cs.hTotal * 4 / 10
	if cs.gen < 1 {
		cs.gen = 1
	}
	if cs.gen > cs.normalSources {
		cs.gen = cs.normalSources
	}
	cs.common = n / 50
	if cs.common < 2 {
		cs.common = 2
	}
	maxCommon := cs.hTotal - cs.gen - 1
	if cs.common > maxCommon {
		cs.common = maxCommon
	}
	if cs.common < 2 {
		cs.gen = cs.hTotal - 3
		if cs.gen < 1 {
			cs.gen = 1
		}
		cs.common = cs.hTotal - cs.gen - 1
	}
	if cs.common < 1 {
		return counts{}, errors.New("file budget is too small for common headers")
	}
	cs.moduleHeaders = cs.hTotal - cs.gen - cs.common
	if cs.moduleHeaders < 1 {
		return counts{}, errors.New("file budget is too small for module headers")
	}
	cs.modularTotal = cs.normalSources + cs.moduleHeaders
	return cs, nil
}

func buildPlan(files int, seed uint64) (*plan, error) {
	cs, err := computeCounts(files)
	if err != nil {
		return nil, err
	}
	rng := newRand(seed)
	p := &plan{counts: cs, seed: seed}

	buildModules(p, rng)
	buildCommonHeaders(p, rng)
	buildGenHeaders(p)
	fillHeaderSignatures(p, rng)
	assignCommonFuncDecls(p)
	assignModuleHeaderCommonIncludes(p, rng)
	planSourceIncludes(p, rng)
	planBigFiles(p, rng)

	p.dirs = []string{"include", "gen", "big", "src"}
	for _, mod := range p.modules {
		p.dirs = append(p.dirs, mod.dir)
	}
	return p, nil
}

func splitModuleSizes(rng *rand.Rand, total int) []int {
	if total <= 200 {
		return []int{total}
	}
	var sizes []int
	rem := total
	for rem > 200 {
		hi := 200
		if rem-50 < hi {
			hi = rem - 50
		}
		size := 50 + rng.IntN(hi-50+1)
		sizes = append(sizes, size)
		rem -= size
	}
	sizes = append(sizes, rem)
	return sizes
}

func allocateModuleHeaders(sizes []int, moduleHeaders, modularTotal int) []int {
	hdrCounts := make([]int, len(sizes))
	sumH := 0
	for i, size := range sizes {
		h := size * moduleHeaders / modularTotal
		if h < 1 {
			h = 1
		}
		if h > size-1 {
			h = size - 1
		}
		hdrCounts[i] = h
		sumH += h
	}
	for sumH < moduleHeaders {
		best := -1
		for i, size := range sizes {
			if hdrCounts[i] >= size-1 {
				continue
			}
			if best < 0 || size-1-hdrCounts[i] > sizes[best]-1-hdrCounts[best] {
				best = i
			}
		}
		if best < 0 {
			break
		}
		hdrCounts[best]++
		sumH++
	}
	for sumH > moduleHeaders {
		best := -1
		for i := range sizes {
			if hdrCounts[i] <= 1 {
				continue
			}
			if best < 0 || hdrCounts[i] > hdrCounts[best] {
				best = i
			}
		}
		if best < 0 {
			break
		}
		hdrCounts[best]--
		sumH--
	}
	return hdrCounts
}

func buildModules(p *plan, rng *rand.Rand) {
	cs := p.counts
	sizes := splitModuleSizes(rng, cs.modularTotal)
	hdrCounts := allocateModuleHeaders(sizes, cs.moduleHeaders, cs.modularTotal)

	totalHeaders := 0
	totalSources := 0
	for i, size := range sizes {
		idx := i + 1
		hCount := hdrCounts[i]
		sCount := size - hCount
		if sCount < 1 {
			sCount = 1
			hCount = size - 1
		}
		totalHeaders += hCount
		totalSources += sCount

		mod := &moduleDef{
			index:   idx,
			dir:     fmt.Sprintf("src/mod%03d", idx),
			headers: make([]*headerDef, 0, hCount),
			sources: make([]*sourceDef, 0, sCount),
		}
		for j := 1; j <= hCount; j++ {
			ident := fmt.Sprintf("m%03d_%03d", idx, j)
			h := &headerDef{
				kind:        headerModule,
				path:        mod.dir + "/" + ident + ".h",
				guard:       fmt.Sprintf("M%03d_%03d_H", idx, j),
				identPrefix: ident,
				macroPrefix: fmt.Sprintf("M%03d_%03d", idx, j),
			}
			mod.headers = append(mod.headers, h)
			p.moduleHeaders = append(p.moduleHeaders, h)
		}
		for k := 1; k <= sCount; k++ {
			ident := fmt.Sprintf("m%03d_s%03d", idx, k)
			nFuncs := 2 + rng.IntN(2)
			funcs := make([]string, nFuncs)
			for fi := range funcs {
				funcs[fi] = fmt.Sprintf("%s_f%d", ident, fi)
			}
			src := &sourceDef{
				path:  mod.dir + "/" + ident + ".c",
				mod:   idx,
				seq:   k,
				funcs: funcs,
			}
			mod.sources = append(mod.sources, src)
			p.sources = append(p.sources, src)
		}
		for k, src := range mod.sources {
			hi := k % len(mod.headers)
			mod.headers[hi].funcDecls = append(mod.headers[hi].funcDecls, funcDecl{
				name: src.funcs[0],
				mod:  idx,
			})
		}
		p.modules = append(p.modules, mod)
	}
	p.counts.normalSources = totalSources
	p.counts.moduleHeaders = totalHeaders
}

func buildCommonHeaders(p *plan, rng *rand.Rand) {
	n := p.counts.common
	for i := 0; i < n; i++ {
		seq := i + 1
		ident := fmt.Sprintf("common_%04d", seq)
		h := &headerDef{
			kind:        headerCommon,
			path:        "include/" + ident + ".h",
			guard:       fmt.Sprintf("COMMON_%04d_H", seq),
			identPrefix: ident,
			macroPrefix: fmt.Sprintf("COMMON_%04d", seq),
		}
		p.commonHeaders = append(p.commonHeaders, h)
	}

	levels := 4 + rng.IntN(3)
	if levels > n {
		levels = n
	}
	if levels < 2 {
		levels = 2
	}
	levelCounts := make([]int, levels)
	for l := range levelCounts {
		levelCounts[l] = 1
	}
	rest := n - levels
	for i := 0; i < rest; i++ {
		levelCounts[i%levels]++
	}
	starts := make([]int, levels)
	pos := 0
	for l := 0; l < levels; l++ {
		starts[l] = pos
		pos += levelCounts[l]
	}
	for l := 0; l < levels; l++ {
		start := starts[l]
		for k := 0; k < levelCounts[l]; k++ {
			h := p.commonHeaders[start+k]
			if l == 0 {
				h.systemIncludes = append(h.systemIncludes, "<stdint.h>")
				continue
			}
			prevStart := starts[l-1]
			idx1 := prevStart + rng.IntN(levelCounts[l-1])
			h.includes = append(h.includes, p.commonHeaders[idx1])
			if rng.IntN(2) == 0 {
				tl := rng.IntN(l)
				idx2 := starts[tl] + rng.IntN(levelCounts[tl])
				if idx2 != idx1 {
					h.includes = append(h.includes, p.commonHeaders[idx2])
				}
			}
		}
	}
}

func buildGenHeaders(p *plan) {
	for i := 0; i < p.counts.gen; i++ {
		seq := i + 1
		ident := fmt.Sprintf("g%05d", seq)
		h := &headerDef{
			kind:           headerGen,
			path:           "gen/" + ident + ".pb-c.h",
			guard:          fmt.Sprintf("G%05d_PB_C_H", seq),
			identPrefix:    ident,
			macroPrefix:    fmt.Sprintf("G%05d", seq),
			systemIncludes: []string{"<stddef.h>"},
		}
		p.genHeaders = append(p.genHeaders, h)
	}
}

func fillHeaderSignatures(p *plan, rng *rand.Rand) {
	all := make([]*headerDef, 0, len(p.commonHeaders)+len(p.moduleHeaders)+len(p.genHeaders))
	all = append(all, p.commonHeaders...)
	all = append(all, p.moduleHeaders...)
	all = append(all, p.genHeaders...)
	for _, h := range all {
		fillHeader(h, rng)
	}
}

func fillHeader(h *headerDef, rng *rand.Rand) {
	nMacros := 2 + rng.IntN(7)
	for i := 0; i < nMacros; i++ {
		switch {
		case i == 0:
			h.macros = append(h.macros, macroDef{
				name:  h.macroPrefix + "_M0",
				value: 1 + rng.IntN(10000),
			})
		case i%2 == 1:
			h.macros = append(h.macros, macroDef{
				name: fmt.Sprintf("%s_FN%d", h.macroPrefix, i),
				fn:   true,
			})
		default:
			h.macros = append(h.macros, macroDef{
				name:  fmt.Sprintf("%s_M%d", h.macroPrefix, i),
				value: 1 + rng.IntN(10000),
			})
		}
	}
	nTypes := 1 + rng.IntN(3)
	for i := 0; i < nTypes; i++ {
		kind := "struct"
		suffix := "t"
		if i == 1 || (i > 1 && rng.IntN(2) == 0) {
			kind = "union"
			suffix = "u"
		}
		tag := fmt.Sprintf("%s_%s%d", h.identPrefix, suffix, i)
		h.types = append(h.types, typeDef{kind: kind, tag: tag, alias: tag})
	}
}

func assignCommonFuncDecls(p *plan) {
	modCount := len(p.modules)
	for ci, h := range p.commonHeaders {
		n := 2 + ci%3
		if n > len(p.sources) {
			n = len(p.sources)
		}
		if n < 1 {
			continue
		}
		seen := make(map[string]bool, n)
		for j := 0; j < n; j++ {
			mi := 0
			if modCount > 1 {
				mi = (ci + j) % modCount
			}
			mod := p.modules[mi]
			if len(mod.sources) == 0 {
				continue
			}
			si := (ci*17 + j*5) % len(mod.sources)
			name := mod.sources[si].funcs[0]
			if seen[name] {
				continue
			}
			seen[name] = true
			h.funcDecls = append(h.funcDecls, funcDecl{name: name, mod: mod.index})
		}
	}
}

func assignModuleHeaderCommonIncludes(p *plan, rng *rand.Rand) {
	nCommon := len(p.commonHeaders)
	for _, h := range p.moduleHeaders {
		count := 1 + rng.IntN(2)
		if count > nCommon {
			count = nCommon
		}
		seen := make(map[int]bool, count)
		for len(h.includes) < count {
			start := rng.IntN(nCommon)
			picked := false
			for off := 0; off < nCommon; off++ {
				idx := (start + off) % nCommon
				if seen[idx] {
					continue
				}
				seen[idx] = true
				h.includes = append(h.includes, p.commonHeaders[idx])
				picked = true
				break
			}
			if !picked {
				break
			}
		}
	}
}

func planSourceIncludes(p *plan, rng *rand.Rand) {
	global := 0
	for _, mod := range p.modules {
		for _, src := range mod.sources {
			hCount := 1 + rng.IntN(3)
			if hCount > len(mod.headers) {
				hCount = len(mod.headers)
			}
			seen := make(map[int]bool, hCount)
			mandatory := (src.seq - 1) % len(mod.headers)
			seen[mandatory] = true
			src.moduleIncludes = append(src.moduleIncludes, mod.headers[mandatory])
			for len(src.moduleIncludes) < hCount {
				start := rng.IntN(len(mod.headers))
				picked := false
				for off := 0; off < len(mod.headers); off++ {
					idx := (start + off) % len(mod.headers)
					if seen[idx] {
						continue
					}
					seen[idx] = true
					src.moduleIncludes = append(src.moduleIncludes, mod.headers[idx])
					picked = true
					break
				}
				if !picked {
					break
				}
			}

			cCount := rng.IntN(3)
			if cCount > len(p.commonHeaders) {
				cCount = len(p.commonHeaders)
			}
			seenCommon := make(map[int]bool, cCount)
			for len(src.commonIncludes) < cCount {
				start := rng.IntN(len(p.commonHeaders))
				picked := false
				for off := 0; off < len(p.commonHeaders); off++ {
					idx := (start + off) % len(p.commonHeaders)
					if seenCommon[idx] {
						continue
					}
					seenCommon[idx] = true
					src.commonIncludes = append(src.commonIncludes, p.commonHeaders[idx])
					picked = true
					break
				}
				if !picked {
					break
				}
			}

			src.genInclude = p.genHeaders[global%len(p.genHeaders)]
			global++
		}
	}
}

func planBigFiles(p *plan, rng *rand.Rand) {
	span := (bigMaxBytes - bigMinBytes) - bigTargetSlack
	if span < 1 {
		span = 1
	}
	for i := 0; i < p.counts.big; i++ {
		target := bigMinBytes + rng.IntN(span)
		p.bigs = append(p.bigs, &bigDef{
			path:        fmt.Sprintf("big/big_%02d.c", i),
			index:       i,
			targetBytes: target,
		})
	}
}
