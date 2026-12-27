package synthrepo_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"lwclangd/internal/synthrepo"
)

func generateRepo(t *testing.T, dir string, files int, seed uint64) synthrepo.Manifest {
	t.Helper()
	m, err := synthrepo.Generate(synthrepo.Options{
		OutDir: dir,
		Files:  files,
		Seed:   seed,
	})
	if err != nil {
		t.Fatalf("Generate(%d, %d): %v", files, seed, err)
	}
	return m
}

func walkTree(t *testing.T, root string) ([]string, map[string]int64) {
	t.Helper()
	var files []string
	sizes := make(map[string]int64)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		files = append(files, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		sizes[rel] = info.Size()
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	sort.Strings(files)
	return files, sizes
}

func countDirs(t *testing.T, root string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != root {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk dirs %s: %v", root, err)
	}
	return n
}

func TestGenerateDeterministic(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	mA := generateRepo(t, dirA, 300, 7)
	mB := generateRepo(t, dirB, 300, 7)
	if mA != mB {
		t.Fatalf("manifests differ:\nA=%+v\nB=%+v", mA, mB)
	}

	filesA, sizesA := walkTree(t, dirA)
	filesB, sizesB := walkTree(t, dirB)
	if len(filesA) != len(filesB) {
		t.Fatalf("file count differs: %d vs %d", len(filesA), len(filesB))
	}
	for i := range filesA {
		if filesA[i] != filesB[i] {
			t.Fatalf("path %d differs: %q vs %q", i, filesA[i], filesB[i])
		}
		rel := filesA[i]
		if sizesA[rel] != sizesB[rel] {
			t.Fatalf("size of %s differs: %d vs %d", rel, sizesA[rel], sizesB[rel])
		}
		contentA, err := os.ReadFile(filepath.Join(dirA, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read A %s: %v", rel, err)
		}
		contentB, err := os.ReadFile(filepath.Join(dirB, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read B %s: %v", rel, err)
		}
		if !bytes.Equal(contentA, contentB) {
			t.Fatalf("content of %s differs", rel)
		}
	}

	manifestA, err := os.ReadFile(filepath.Join(dirA, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest A: %v", err)
	}
	manifestB, err := os.ReadFile(filepath.Join(dirB, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest B: %v", err)
	}
	if !bytes.Equal(manifestA, manifestB) {
		t.Fatalf("manifest.json bytes differ:\nA=%s\nB=%s", manifestA, manifestB)
	}
}

func TestCorpusCoverageAndManifest(t *testing.T) {
	const fileBudget = 300
	dir := filepath.Join(t.TempDir(), "corpus")
	m := generateRepo(t, dir, fileBudget, 1)

	files, sizes := walkTree(t, dir)
	var cFiles, hFiles int
	var corpusBytes int64
	fileSet := make(map[string]bool, len(files))
	for _, rel := range files {
		fileSet[rel] = true
		switch {
		case strings.HasSuffix(rel, ".c"):
			cFiles++
		case strings.HasSuffix(rel, ".h"):
			hFiles++
		}
		if rel != "manifest.json" {
			corpusBytes += sizes[rel]
		}
	}

	if m.Files != fileBudget || m.CFiles+m.HFiles != fileBudget {
		t.Fatalf("manifest file counts inconsistent: %+v", m)
	}
	if cFiles != m.CFiles || hFiles != m.HFiles || cFiles+hFiles != fileBudget {
		t.Fatalf("actual c/h counts %d/%d do not match manifest %d/%d", cFiles, hFiles, m.CFiles, m.HFiles)
	}
	if m.Bytes != corpusBytes {
		t.Fatalf("manifest bytes=%d, actual=%d", m.Bytes, corpusBytes)
	}
	if m.Dirs != countDirs(t, dir) {
		t.Fatalf("manifest dirs=%d, actual=%d", m.Dirs, countDirs(t, dir))
	}
	if m.Generator != synthrepo.GeneratorName || m.Seed != 1 {
		t.Fatalf("unexpected manifest header: %+v", m)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var decoded synthrepo.Manifest
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if decoded != m {
		t.Fatalf("decoded manifest %+v differs from returned %+v", decoded, m)
	}
	const prefix = `{"generator":"synthrepo-v1","seed":1,"files":300,"c_files":`
	if !strings.HasPrefix(string(raw), prefix) {
		t.Fatalf("manifest field order/prefix mismatch: %s", raw)
	}

	hasInclude := false
	hasObjectMacro := false
	hasFunctionMacro := false
	hasStruct := false
	hasUnion := false
	hasArrow := false
	hasObjField := false
	hasArrField := false
	hasGenSuffix := false
	hasCrossCall := false

	sourceIncludeRe := regexp.MustCompile(`(?m)^#include\s+"([^"]+)"`)
	defineRe := regexp.MustCompile(`(?m)^#define\s+([A-Za-z_][A-Za-z0-9_]*)(\(([^)]*)\))?`)
	callRe := regexp.MustCompile(`\bm(\d+)_s\d+_f\d+\(a, b\)`)
	moduleHeaderIncludes := make(map[string]int)

	for _, rel := range files {
		if !strings.HasSuffix(rel, ".h") && !strings.HasSuffix(rel, ".c") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		content := string(data)
		if strings.Contains(content, "#include") {
			hasInclude = true
		}

		if strings.HasSuffix(rel, ".h") {
			if !strings.HasPrefix(content, "#ifndef ") {
				t.Fatalf("%s missing header guard", rel)
			}
			lines := strings.Split(content, "\n")
			guard := strings.Fields(lines[0])[1]
			if !strings.HasPrefix(lines[1], "#define "+guard) {
				t.Fatalf("%s guard define mismatch: %q", rel, lines[1])
			}
			if !strings.Contains(content, "#endif") {
				t.Fatalf("%s missing #endif", rel)
			}
			objCount := 0
			fnCount := 0
			for _, match := range defineRe.FindAllStringSubmatch(content, -1) {
				if match[1] == guard {
					continue
				}
				if match[2] != "" {
					fnCount++
				} else {
					objCount++
				}
			}
			if objCount+fnCount < 2 || objCount+fnCount > 8 {
				t.Fatalf("%s macro count %d (obj=%d fn=%d) outside 2..8", rel, objCount+fnCount, objCount, fnCount)
			}
			if objCount == 0 || fnCount == 0 {
				t.Fatalf("%s expected both object and function macros (obj=%d fn=%d)", rel, objCount, fnCount)
			}
			typeCount := 0
			for _, line := range strings.Split(content, "\n") {
				if (strings.HasPrefix(line, "struct ") || strings.HasPrefix(line, "union ")) && strings.HasSuffix(line, "{") {
					typeCount++
				}
			}
			if typeCount < 1 || typeCount > 3 {
				t.Fatalf("%s type definition count %d outside 1..3", rel, typeCount)
			}
			if strings.Contains(content, "struct ") {
				hasStruct = true
			}
			if strings.Contains(content, "union ") {
				hasUnion = true
			}
			if objCount > 0 {
				hasObjectMacro = true
			}
			if fnCount > 0 {
				hasFunctionMacro = true
			}
		}

		if strings.HasSuffix(rel, ".c") && strings.HasPrefix(rel, "src/") {
			if strings.Contains(content, "->") {
				hasArrow = true
			}
			if regexp.MustCompile(`\bobj\.value\b`).MatchString(content) &&
				regexp.MustCompile(`\bptr->value\b`).MatchString(content) &&
				regexp.MustCompile(`\barr\[[0-9]+\]\.flags\b`).MatchString(content) {
				hasObjField = true
				hasArrField = true
			}
			if !regexp.MustCompile(`(?m)^int m\d+_s\d+_f0\(int a, int b\) \{`).MatchString(content) {
				t.Fatalf("%s does not define an expected function", rel)
			}
			moduleInc := 0
			commonInc := 0
			genInc := 0
			sourceMod := ""
			if parts := strings.Split(rel, "/"); len(parts) >= 2 {
				sourceMod = parts[1]
			}
			for _, match := range sourceIncludeRe.FindAllStringSubmatch(content, -1) {
				inc := match[1]
				resolved := path.Clean(path.Join(path.Dir(rel), inc))
				if !fileSet[resolved] {
					t.Fatalf("%s includes missing local file %s -> %s", rel, inc, resolved)
				}
				switch {
				case strings.HasPrefix(resolved, "include/"):
					commonInc++
				case strings.HasPrefix(resolved, "gen/") && strings.HasSuffix(resolved, ".pb-c.h"):
					genInc++
					hasGenSuffix = true
				case strings.HasPrefix(resolved, "src/") && strings.HasSuffix(resolved, ".h"):
					if path.Dir(resolved) != path.Dir(rel) {
						t.Fatalf("%s includes non-local module header %s", rel, resolved)
					}
					moduleInc++
					moduleHeaderIncludes[resolved]++
				default:
					t.Fatalf("%s has unexpected include %s", rel, inc)
				}
			}
			if moduleInc < 1 || moduleInc > 3 {
				t.Fatalf("%s includes %d module headers, want 1..3", rel, moduleInc)
			}
			if commonInc < 0 || commonInc > 2 {
				t.Fatalf("%s includes %d common headers, want 0..2", rel, commonInc)
			}
			if genInc != 1 {
				t.Fatalf("%s includes %d generated headers, want 1", rel, genInc)
			}
			modPrefix := strings.TrimPrefix(sourceMod, "mod")
			for _, match := range callRe.FindAllStringSubmatch(content, -1) {
				if match[1] != modPrefix {
					hasCrossCall = true
				}
			}
		}
	}

	if !hasInclude || !hasObjectMacro || !hasFunctionMacro || !hasStruct || !hasUnion ||
		!hasArrow || !hasObjField || !hasArrField || !hasGenSuffix || !hasCrossCall {
		t.Fatalf("content coverage missing: include=%v objMacro=%v fnMacro=%v struct=%v union=%v arrow=%v objField=%v arrField=%v genSuffix=%v crossCall=%v",
			hasInclude, hasObjectMacro, hasFunctionMacro, hasStruct, hasUnion, hasArrow, hasObjField, hasArrField, hasGenSuffix, hasCrossCall)
	}

	moduleHeaderCount := 0
	for rel := range fileSet {
		if strings.HasPrefix(rel, "src/") && strings.HasSuffix(rel, ".h") {
			moduleHeaderCount++
			if moduleHeaderIncludes[rel] < 2 {
				t.Fatalf("module header %s included by only %d sources, want >=2", rel, moduleHeaderIncludes[rel])
			}
		}
	}
	if moduleHeaderCount == 0 {
		t.Fatal("no module headers generated")
	}

	bigFiles := 0
	for _, rel := range files {
		if !strings.HasPrefix(rel, "big/") || !strings.HasSuffix(rel, ".c") {
			continue
		}
		bigFiles++
		if sizes[rel] < 1<<20 {
			t.Fatalf("big file %s is %d bytes, want >= 1MiB", rel, sizes[rel])
		}
		if sizes[rel] > 3<<20 {
			t.Fatalf("big file %s is %d bytes, want <= 3MiB", rel, sizes[rel])
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		content := string(data)
		if strings.Count(content, "{") != strings.Count(content, "}") {
			t.Fatalf("big file %s has unbalanced braces", rel)
		}
		if !regexp.MustCompile(`(?m)^#define BIG_\d+_FN\d+\(x, y\)`).MatchString(content) {
			t.Fatalf("big file %s missing function-like macros", rel)
		}
		if strings.Count(content, "(int a, int b) {") < 100 {
			t.Fatalf("big file %s has too few functions", rel)
		}
		if !strings.Contains(content, "->") || !strings.Contains(content, ".value") {
			t.Fatalf("big file %s missing member accesses", rel)
		}
	}
	if bigFiles != 4 {
		t.Fatalf("got %d big files, want 4", bigFiles)
	}

	makefile, err := os.ReadFile(filepath.Join(dir, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	if !strings.Contains(string(makefile), "SUBDIRS") || !strings.Contains(string(makefile), "$(MAKE) -C") {
		t.Fatalf("Makefile missing recursive build rules:\n%s", makefile)
	}
	genFiles := 0
	for rel := range fileSet {
		if strings.HasPrefix(rel, "gen/") && strings.HasSuffix(rel, ".pb-c.h") {
			genFiles++
		}
	}
	if genFiles == 0 {
		t.Fatal("no generated .pb-c.h headers")
	}
}

func TestIncludeGraphIsAcyclicDAG(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "corpus")
	generateRepo(t, dir, 300, 2)
	files, _ := walkTree(t, dir)
	fileSet := make(map[string]bool, len(files))
	for _, rel := range files {
		fileSet[rel] = true
	}

	includeRe := regexp.MustCompile(`(?m)^#include\s+"([^"]+)"`)
	graph := make(map[string][]string)
	for _, rel := range files {
		if !strings.HasSuffix(rel, ".c") && !strings.HasSuffix(rel, ".h") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for _, match := range includeRe.FindAllStringSubmatch(string(data), -1) {
			target := path.Clean(path.Join(path.Dir(rel), match[1]))
			if !fileSet[target] {
				t.Fatalf("%s includes missing target %s", rel, target)
			}
			graph[rel] = append(graph[rel], target)
		}
	}

	state := make(map[string]int, len(graph))
	var visit func(node string)
	visit = func(node string) {
		switch state[node] {
		case 1:
			t.Fatalf("include cycle detected at %s", node)
		case 2:
			return
		}
		state[node] = 1
		for _, dep := range graph[node] {
			visit(dep)
		}
		state[node] = 2
	}
	var nodes []string
	for node := range graph {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		visit(node)
	}

	commonNodes := make(map[string]bool)
	commonEdges := 0
	for node := range graph {
		if strings.HasPrefix(node, "include/") && strings.HasSuffix(node, ".h") {
			commonNodes[node] = true
		}
	}
	for node := range commonNodes {
		for _, dep := range graph[node] {
			if commonNodes[dep] {
				commonEdges++
			}
		}
	}
	if commonEdges == 0 {
		t.Fatal("common headers have no include edges between them")
	}

	depthMemo := make(map[string]int, len(commonNodes))
	var depth func(node string) int
	depth = func(node string) int {
		if d, ok := depthMemo[node]; ok {
			return d
		}
		best := 1
		for _, dep := range graph[node] {
			if !commonNodes[dep] {
				continue
			}
			if d := depth(dep) + 1; d > best {
				best = d
			}
		}
		depthMemo[node] = best
		return best
	}
	maxDepth := 0
	for node := range commonNodes {
		if d := depth(node); d > maxDepth {
			maxDepth = d
		}
	}
	if maxDepth < 2 || maxDepth > 6 {
		t.Fatalf("common header include depth %d outside 2..6", maxDepth)
	}
}

func TestGenerateOutDirRules(t *testing.T) {
	base := t.TempDir()

	fresh := filepath.Join(base, "fresh", "nested")
	m := generateRepo(t, fresh, synthrepo.MinFiles, 3)
	if m.Files != synthrepo.MinFiles {
		t.Fatalf("files=%d, want %d", m.Files, synthrepo.MinFiles)
	}

	nonEmpty := filepath.Join(base, "nonempty")
	if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	marker := filepath.Join(nonEmpty, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if _, err := synthrepo.Generate(synthrepo.Options{OutDir: nonEmpty, Files: synthrepo.MinFiles, Seed: 3}); err == nil {
		t.Fatal("Generate on non-empty directory succeeded without Force")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("existing marker removed on failed Generate: %v", err)
	}

	if _, err := synthrepo.Generate(synthrepo.Options{OutDir: nonEmpty, Files: synthrepo.MinFiles, Seed: 3, Force: true}); err != nil {
		t.Fatalf("Generate with Force: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker still exists after Force overwrite")
	}
	if _, err := os.Stat(filepath.Join(nonEmpty, "manifest.json")); err != nil {
		t.Fatalf("manifest missing after Force overwrite: %v", err)
	}
}
