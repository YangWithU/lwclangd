package synthrepo

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"path"
	"path/filepath"
	"strings"
)

func includeRel(fromPath, toPath string) string {
	fromDir := path.Dir(fromPath)
	rel, err := filepath.Rel(filepath.FromSlash(fromDir), filepath.FromSlash(toPath))
	if err != nil {
		return toPath
	}
	return filepath.ToSlash(rel)
}

func renderHeader(h *headerDef, buf *bytes.Buffer) {
	buf.Reset()
	fmt.Fprintf(buf, "#ifndef %s\n#define %s\n\n", h.guard, h.guard)
	for _, dep := range h.includes {
		fmt.Fprintf(buf, "#include \"%s\"\n", includeRel(h.path, dep.path))
	}
	for _, sys := range h.systemIncludes {
		fmt.Fprintf(buf, "#include %s\n", sys)
	}
	if len(h.includes) > 0 || len(h.systemIncludes) > 0 {
		buf.WriteString("\n")
	}
	for _, m := range h.macros {
		if m.fn {
			fmt.Fprintf(buf, "#define %s(x, y) (((x) + (y)) + %s)\n", m.name, h.macros[0].name)
			continue
		}
		fmt.Fprintf(buf, "#define %s %d\n", m.name, m.value)
	}
	buf.WriteString("\n")
	for _, t := range h.types {
		renderType(buf, t)
	}
	for _, d := range h.funcDecls {
		fmt.Fprintf(buf, "int %s(int a, int b);\n", d.name)
	}
	if len(h.funcDecls) > 0 {
		buf.WriteString("\n")
	}
	fmt.Fprintf(buf, "#endif /* %s */\n", h.guard)
}

func renderType(buf *bytes.Buffer, t typeDef) {
	fmt.Fprintf(buf, "%s %s {\n", t.kind, t.tag)
	if t.kind == "struct" {
		fmt.Fprintf(buf, "    int id;\n    long value;\n    unsigned int flags;\n    struct %s *next;\n    int data[4];\n};\n", t.tag)
	} else {
		buf.WriteString("    int id;\n    long value;\n    unsigned int flags;\n};\n")
	}
	fmt.Fprintf(buf, "typedef %s %s %s;\n\n", t.kind, t.tag, t.alias)
}

func renderSource(src *sourceDef, buf *bytes.Buffer, rng *rand.Rand) {
	buf.Reset()
	for _, h := range src.moduleIncludes {
		fmt.Fprintf(buf, "#include \"%s\"\n", includeRel(src.path, h.path))
	}
	for _, h := range src.commonIncludes {
		fmt.Fprintf(buf, "#include \"%s\"\n", includeRel(src.path, h.path))
	}
	if src.genInclude != nil {
		fmt.Fprintf(buf, "#include \"%s\"\n", includeRel(src.path, src.genInclude.path))
	}
	buf.WriteString("\n")

	included := make([]*headerDef, 0, len(src.moduleIncludes)+len(src.commonIncludes)+1)
	included = append(included, src.moduleIncludes...)
	included = append(included, src.commonIncludes...)
	if src.genInclude != nil {
		included = append(included, src.genInclude)
	}

	var objMacros, fnMacros []macroDef
	var structTypes, unionTypes []typeDef
	for _, h := range included {
		for _, m := range h.macros {
			if m.fn {
				fnMacros = append(fnMacros, m)
			} else {
				objMacros = append(objMacros, m)
			}
		}
		for _, t := range h.types {
			if t.kind == "struct" {
				structTypes = append(structTypes, t)
			} else {
				unionTypes = append(unionTypes, t)
			}
		}
	}

	var cross []funcDecl
	for _, h := range src.commonIncludes {
		for _, d := range h.funcDecls {
			if d.mod != src.mod {
				cross = append(cross, d)
			}
		}
	}
	for _, mh := range src.moduleIncludes {
		for _, h := range mh.includes {
			for _, d := range h.funcDecls {
				if d.mod != src.mod {
					cross = append(cross, d)
				}
			}
		}
	}
	own := make(map[string]bool, len(src.funcs))
	for _, name := range src.funcs {
		own[name] = true
	}
	var local []funcDecl
	for _, mh := range src.moduleIncludes {
		for _, d := range mh.funcDecls {
			if d.mod == src.mod && !own[d.name] {
				local = append(local, d)
			}
		}
	}

	pickCall := func() string {
		if len(cross) > 0 {
			return cross[rng.IntN(len(cross))].name
		}
		if len(local) > 0 {
			return local[rng.IntN(len(local))].name
		}
		return ""
	}

	for fi, fn := range src.funcs {
		if fi > 0 {
			buf.WriteString("\n")
		}
		objM := objMacros[rng.IntN(len(objMacros))]
		fnM := fnMacros[rng.IntN(len(fnMacros))]
		st := structTypes[rng.IntN(len(structTypes))]
		call := pickCall()
		useUnion := len(unionTypes) > 0 && rng.IntN(3) == 0
		var ut typeDef
		if useUnion {
			ut = unionTypes[rng.IntN(len(unionTypes))]
		}

		fmt.Fprintf(buf, "int %s(int a, int b) {\n", fn)
		fmt.Fprintf(buf, "    struct %s obj;\n", st.tag)
		fmt.Fprintf(buf, "    struct %s *ptr = &obj;\n", st.tag)
		fmt.Fprintf(buf, "    struct %s arr[2];\n", st.tag)
		if useUnion {
			fmt.Fprintf(buf, "    union %s uni;\n", ut.tag)
		}
		buf.WriteString("    obj.id = a;\n")
		fmt.Fprintf(buf, "    obj.value = (long)a + %s;\n", objM.name)
		fmt.Fprintf(buf, "    ptr->value = obj.value + %s(a, b);\n", fnM.name)
		buf.WriteString("    arr[1].flags = (unsigned int)ptr->value;\n")
		buf.WriteString("    obj.next = ptr;\n")
		buf.WriteString("    arr[0].id = b;\n")
		if useUnion {
			buf.WriteString("    uni.value = (long)b;\n")
			buf.WriteString("    obj.value += uni.value;\n")
		}
		if call != "" {
			fmt.Fprintf(buf, "    if (arr[1].flags > 0) {\n        return (int)(%s(a, b) + obj.value);\n    }\n", call)
		}
		buf.WriteString("    return (int)(ptr->id + arr[0].id);\n}\n")
	}
}

func renderBig(b *bigDef, common *headerDef, gen *headerDef, buf *bytes.Buffer) {
	buf.Reset()
	prefix := fmt.Sprintf("BIG_%02d", b.index)
	fmt.Fprintf(buf, "/* Generated big source file. */\n")
	fmt.Fprintf(buf, "#include \"%s\"\n", includeRel(b.path, common.path))
	fmt.Fprintf(buf, "#include \"%s\"\n\n", includeRel(b.path, gen.path))

	const macroCount = 64
	for i := 0; i < macroCount; i++ {
		fmt.Fprintf(buf, "#define %s_M%d %d\n", prefix, i, 100+i)
	}
	for i := 0; i < macroCount; i++ {
		fmt.Fprintf(buf, "#define %s_FN%d(x, y) (((x) + (y)) + %s_M%d)\n", prefix, i, prefix, i)
	}
	buf.WriteString("\n")
	fmt.Fprintf(buf, "struct big_%02d_state {\n", b.index)
	buf.WriteString("    int id;\n    long value;\n    unsigned int flags;\n")
	fmt.Fprintf(buf, "    struct big_%02d_state *next;\n", b.index)
	buf.WriteString("    int data[4];\n};\n")
	fmt.Fprintf(buf, "typedef struct big_%02d_state big_%02d_state;\n\n", b.index, b.index)

	for fn := 0; buf.Len() < b.targetBytes; fn++ {
		fmt.Fprintf(buf, "int big_%02d_fn%d(int a, int b) {\n", b.index, fn)
		fmt.Fprintf(buf, "    struct big_%02d_state obj;\n", b.index)
		fmt.Fprintf(buf, "    struct big_%02d_state *ptr = &obj;\n", b.index)
		fmt.Fprintf(buf, "    struct big_%02d_state arr[2];\n", b.index)
		fmt.Fprintf(buf, "    obj.value = (long)a + %s_M%d;\n", prefix, fn%macroCount)
		fmt.Fprintf(buf, "    ptr->value = obj.value + %s_FN%d(a, b);\n", prefix, fn%macroCount)
		buf.WriteString("    arr[1].flags = (unsigned int)ptr->value;\n")
		buf.WriteString("    obj.next = ptr;\n")
		fmt.Fprintf(buf, "    return (int)(ptr->value + arr[1].flags + %s_M%d);\n", prefix, (fn+1)%macroCount)
		buf.WriteString("}\n\n")
	}
}

func renderMakefile(p *plan, buf *bytes.Buffer) {
	buf.Reset()
	buf.WriteString("# Generated by synthcorpus. Do not edit.\n")
	dirs := make([]string, 0, len(p.modules)+1)
	for _, mod := range p.modules {
		dirs = append(dirs, mod.dir)
	}
	dirs = append(dirs, "big")
	fmt.Fprintf(buf, "SUBDIRS = %s\n\n", strings.Join(dirs, " "))
	buf.WriteString(".PHONY: all $(SUBDIRS)\n")
	buf.WriteString("all: $(SUBDIRS)\n\n")
	buf.WriteString("$(SUBDIRS):\n\t$(MAKE) -C $@\n")
}
