package config

import (
	"reflect"
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func TestParseCompileCommandsArguments(t *testing.T) {
	base := host("/work/proj")
	data := []byte(`[
  {
    "directory": "build",
    "file": "../src/a.c",
    "arguments": [
      "cc", "-I", "include", "-Isrc", "-isystem", "/sys/inc",
      "-isystem=other", "-DFOO", "-D", "BAR=2", "-UOLD",
      "-std=c11", "-c", "a.c", "-o", "a.o"
    ]
  }
]`)
	cc, err := ParseCompileCommands(data, base)
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	if got, want := cc.BaseDir, base; got != want {
		t.Errorf("BaseDir = %q, want %q", got, want)
	}
	if len(cc.Entries) != 1 {
		t.Fatalf("len(Entries) = %d, want 1", len(cc.Entries))
	}
	e := cc.Entries[0]
	if got, want := e.Directory, host("/work/proj/build"); got != want {
		t.Errorf("Directory = %q, want %q", got, want)
	}
	if got, want := e.File, host("/work/proj/src/a.c"); got != want {
		t.Errorf("File = %q, want %q", got, want)
	}
	wantFlags := CompileFlags{
		Includes:       []string{host("/work/proj/build/include"), host("/work/proj/build/src")},
		SystemIncludes: []string{host("/sys/inc"), host("/work/proj/build/other")},
		Defines:        []string{"FOO", "BAR=2"},
		Undefines:      []string{"OLD"},
		Std:            "c11",
	}
	if !reflect.DeepEqual(e.Flags, wantFlags) {
		t.Errorf("Flags = %+v, want %+v", e.Flags, wantFlags)
	}
	if got, want := e.Flags.AllIncludes(), []string{
		host("/work/proj/build/include"),
		host("/work/proj/build/src"),
		host("/sys/inc"),
		host("/work/proj/build/other"),
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("AllIncludes = %v, want %v", got, want)
	}
}

func TestParseCompileCommandsCommand(t *testing.T) {
	base := host("/proj")
	data := []byte(`[
  {
    "directory": "out",
    "file": "src/a.c",
    "command": "cc -I\"inc dir\" -isystem \"C:\\Program Files\\MSVC\" -DFOO -U BAR -std=gnu11 -c src/a.c"
  }
]`)
	cc, err := ParseCompileCommands(data, base)
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	e := cc.Entries[0]
	if got, want := e.Directory, host("/proj/out"); got != want {
		t.Errorf("Directory = %q, want %q", got, want)
	}
	if got, want := e.File, host("/proj/out/src/a.c"); got != want {
		t.Errorf("File = %q, want %q", got, want)
	}
	want := CompileFlags{
		Includes:       []string{host("/proj/out/inc dir")},
		SystemIncludes: []string{host("C:/Program Files/MSVC")},
		Defines:        []string{"FOO"},
		Undefines:      []string{"BAR"},
		Std:            "gnu11",
	}
	if !reflect.DeepEqual(e.Flags, want) {
		t.Errorf("Flags = %+v, want %+v", e.Flags, want)
	}
}

func TestSplitCommand(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    []string
		wantErr bool
	}{
		{name: "plain", in: "cc -c a.c", want: []string{"cc", "-c", "a.c"}},
		{name: "tabs and newlines", in: "cc\t-Iinc\r\n-DX", want: []string{"cc", "-Iinc", "-DX"}},
		{name: "double quotes", in: `cc -I"inc dir" "a b.c"`, want: []string{"cc", "-Iinc dir", "a b.c"}},
		{name: "single quotes", in: `cc -D'X=1' 'a b.c'`, want: []string{"cc", "-DX=1", "a b.c"}},
		{name: "adjacent quoted", in: `cc -I"dir with space"/sub`, want: []string{"cc", "-Idir with space/sub"}},
		{name: "escaped quote in double", in: `cc "a\"b"`, want: []string{"cc", `a"b`}},
		{name: "backslash literal outside quotes", in: `cc -IC:\Program\Files`, want: []string{"cc", `-IC:\Program\Files`}},
		{name: "backslash literal inside double", in: `cc "C:\Program Files\MSVC"`, want: []string{"cc", `C:\Program Files\MSVC`}},
		{name: "empty quoted token", in: `cc ""`, want: []string{"cc", ""}},
		{name: "empty", in: "   ", want: nil},
		{name: "unbalanced double", in: `cc "a`, wantErr: true},
		{name: "unbalanced single", in: `cc 'a`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := splitCommand(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("splitCommand(%q) = %v, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("splitCommand(%q): %v", tc.in, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("splitCommand(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}
}

func TestCompileCommandsLookup(t *testing.T) {
	base := host("/proj")
	data := []byte(`[
  {"directory": ".", "file": "src/a.c", "arguments": ["cc", "-DSRC_A", "-Iinc"]},
  {"directory": ".", "file": "src/b.c", "arguments": ["cc", "-DSRC_B"]},
  {"directory": ".", "file": "src/sub/c.c", "arguments": ["cc", "-DC"]},
  {"directory": ".", "file": "src/a.c", "arguments": ["cc", "-DDUP"]}
]`)
	cc, err := ParseCompileCommands(data, base)
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	if len(cc.Entries) != 4 {
		t.Fatalf("len(Entries) = %d, want 4", len(cc.Entries))
	}

	if f, ok := cc.ForFile(host("/proj/src/a.c")); !ok || !reflect.DeepEqual(f.Defines, []string{"SRC_A"}) {
		t.Errorf("ForFile(a.c) = %+v, %v; want first entry SRC_A", f, ok)
	}
	if f, ok := cc.ForFile("src/a.c"); !ok || !reflect.DeepEqual(f.Defines, []string{"SRC_A"}) {
		t.Errorf("ForFile(relative) = %+v, %v; want SRC_A", f, ok)
	}
	if _, ok := cc.ForFile(host("/proj/src/none.c")); ok {
		t.Error("ForFile(none.c) matched unexpectedly")
	}

	if f, ok := cc.ForDir(host("/proj/src")); !ok || !reflect.DeepEqual(f.Defines, []string{"SRC_A"}) {
		t.Errorf("ForDir(src) = %+v, %v; want first entry SRC_A", f, ok)
	}
	if f, ok := cc.ForDir(host("/proj/src/sub")); !ok || !reflect.DeepEqual(f.Defines, []string{"C"}) {
		t.Errorf("ForDir(src/sub) = %+v, %v; want C", f, ok)
	}
	if _, ok := cc.ForDir(host("/proj/none")); ok {
		t.Error("ForDir(none) matched unexpectedly")
	}

	if f, ok := cc.Lookup(host("/proj/src/a.c")); !ok || !reflect.DeepEqual(f.Defines, []string{"SRC_A"}) {
		t.Errorf("Lookup(a.c) = %+v, %v; want SRC_A", f, ok)
	}
	if f, ok := cc.Lookup(host("/proj/src/header.h")); !ok || !reflect.DeepEqual(f.Defines, []string{"SRC_A"}) {
		t.Errorf("Lookup(header) = %+v, %v; want directory fallback SRC_A", f, ok)
	}
	if _, ok := cc.Lookup(host("/proj/other/header.h")); ok {
		t.Error("Lookup(other header) matched unexpectedly")
	}

	// Mutating returned flags must not affect the database.
	f, _ := cc.ForFile(host("/proj/src/a.c"))
	f.Includes[0] = "mutated"
	again, _ := cc.ForFile(host("/proj/src/a.c"))
	if again.Includes[0] != host("/proj/inc") {
		t.Errorf("returned flags alias database: %v", again.Includes)
	}
}

func TestCompileCommandsWindowsCase(t *testing.T) {
	base := `C:\work\proj`
	data := []byte(`[
  {
    "directory": "C:\\work\\proj",
    "file": "Src\\A.C",
    "arguments": ["cc", "-IInc", "-isystem", "C:\\MSVC\\Include", "-DSTD"],
    "output": "a.o"
  }
]`)
	cc, err := ParseCompileCommands(data, base)
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	if len(cc.Entries) != 1 {
		t.Fatalf("len(Entries) = %d, want 1", len(cc.Entries))
	}
	e := cc.Entries[0]
	if got, want := e.File, host("C:/work/proj/Src/A.C"); got != want {
		t.Errorf("File = %q, want %q", got, want)
	}
	if got, want := e.Flags.Includes, []string{host("C:/work/proj/Inc")}; !reflect.DeepEqual(got, want) {
		t.Errorf("Includes = %v, want %v", got, want)
	}
	if got, want := e.Flags.SystemIncludes, []string{host("C:/MSVC/Include")}; !reflect.DeepEqual(got, want) {
		t.Errorf("SystemIncludes = %v, want %v", got, want)
	}
	if f, ok := cc.ForFile("c:/WORK/proj/src/a.c"); !ok || !reflect.DeepEqual(f.Defines, []string{"STD"}) {
		t.Errorf("case-insensitive ForFile = %+v, %v", f, ok)
	}
	if f, ok := cc.ForDir(`C:\WORK\PROJ\SRC`); !ok || !reflect.DeepEqual(f.Defines, []string{"STD"}) {
		t.Errorf("case-insensitive ForDir = %+v, %v", f, ok)
	}
	if f, ok := cc.Lookup(`C:\WORK\PROJ\SRC\Header.H`); !ok || !reflect.DeepEqual(f.Defines, []string{"STD"}) {
		t.Errorf("case-insensitive Lookup = %+v, %v", f, ok)
	}
}

func TestParseCompileCommandsPrecedenceAndUnknownFields(t *testing.T) {
	data := []byte(`[
  {
    "directory": ".",
    "file": "a.c",
    "arguments": ["cc", "-DFROM_ARGS"],
    "command": "cc -DFROM_COMMAND",
    "output": "a.o",
    "future_field": {"x": 1}
  }
]`)
	cc, err := ParseCompileCommands(data, host("/proj"))
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	if got, want := cc.Entries[0].Flags.Defines, []string{"FROM_ARGS"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Defines = %v, want %v", got, want)
	}
}

func TestParseCompileCommandsEmptyArray(t *testing.T) {
	cc, err := ParseCompileCommands([]byte(`[]`), host("/proj"))
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	if len(cc.Entries) != 0 || len(cc.ByFile) != 0 || len(cc.ByDir) != 0 {
		t.Fatalf("expected empty database, got %+v", cc)
	}
}

func TestParseCompileCommandsErrors(t *testing.T) {
	base := host("/proj")
	cases := []struct {
		name string
		data string
		want string
	}{
		{name: "malformed json", data: `[{`, want: "parse compile_commands"},
		{name: "top level object", data: `{}`, want: "parse compile_commands"},
		{name: "arguments wrong type", data: `[{"directory":".","file":"a.c","arguments":"cc"}]`, want: "parse compile_commands"},
		{name: "missing directory", data: `[{"file":"a.c","arguments":["cc"]}]`, want: "compile_commands[0]: missing directory"},
		{name: "missing file", data: `[{"directory":".","arguments":["cc"]}]`, want: "compile_commands[0]: missing file"},
		{name: "missing command and arguments", data: `[{"directory":".","file":"a.c"}]`, want: "missing command or arguments"},
		{name: "empty arguments and no command", data: `[{"directory":".","file":"a.c","arguments":[]}]`, want: "missing command or arguments"},
		{name: "blank command", data: `[{"directory":".","file":"a.c","command":"   "}]`, want: "missing command or arguments"},
		{name: "unbalanced command quote", data: `[{"directory":".","file":"a.c","command":"cc \"a"}]`, want: "unbalanced quote"},
		{name: "dash I missing value", data: `[{"directory":".","file":"a.c","arguments":["cc","-I"]}]`, want: "-I requires a directory"},
		{name: "isystem missing value", data: `[{"directory":".","file":"a.c","arguments":["cc","-isystem"]}]`, want: "-isystem requires a directory"},
		{name: "isystem empty attached", data: `[{"directory":".","file":"a.c","arguments":["cc","-isystem="]}]`, want: "-isystem requires a directory"},
		{name: "dash D missing value", data: `[{"directory":".","file":"a.c","arguments":["cc","-D"]}]`, want: "-D requires a value"},
		{name: "dash U missing value", data: `[{"directory":".","file":"a.c","arguments":["cc","-U"]}]`, want: "-U requires a value"},
		{name: "std empty", data: `[{"directory":".","file":"a.c","arguments":["cc","-std="]}]`, want: "-std= requires a value"},
		{name: "double dash std empty", data: `[{"directory":".","file":"a.c","arguments":["cc","--std="]}]`, want: "--std= requires a value"},
		{name: "drive relative directory", data: `[{"directory":"C:dir","file":"a.c","arguments":["cc"]}]`, want: "drive-relative path"},
		{name: "drive relative file", data: `[{"directory":".","file":"C:a.c","arguments":["cc"]}]`, want: "drive-relative path"},
		{name: "second entry invalid", data: `[{"directory":".","file":"a.c","arguments":["cc"]},{"directory":".","file":"b.c","arguments":["cc","-I"]}]`, want: "compile_commands[1]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cc, err := ParseCompileCommands([]byte(tc.data), base)
			if err == nil {
				t.Fatalf("ParseCompileCommands succeeded, want error containing %q", tc.want)
			}
			if cc != nil {
				t.Errorf("ParseCompileCommands returned non-nil database with error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want substring %q", err, tc.want)
			}
			if strings.Contains(err.Error(), base) {
				t.Errorf("error leaks base directory: %q", err)
			}
		})
	}
}

func TestCompileCommandsStamp(t *testing.T) {
	var nilCC *CompileCommands
	if !nilCC.NeedsReload(Stamp{}) {
		t.Error("nil database must need reload")
	}
	if nilCC.WithStamp(Stamp{Size: 1}) != nil {
		t.Error("nil WithStamp must return nil")
	}

	cc, err := ParseCompileCommands([]byte(`[]`), host("/proj"))
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	if cc.NeedsReload(Stamp{}) {
		t.Error("fresh database must not need reload for zero stamp")
	}
	stamp := Stamp{ModTimeUnixNano: 123, Size: 456}
	if !cc.NeedsReload(stamp) {
		t.Error("database must need reload for a different stamp")
	}
	stamped := cc.WithStamp(stamp)
	if stamped.NeedsReload(stamp) {
		t.Error("stamped database must match its stamp")
	}
	if cc.Stamp != (Stamp{}) {
		t.Error("WithStamp mutated the original database")
	}
	if !stamped.NeedsReload(Stamp{ModTimeUnixNano: 124, Size: 456}) {
		t.Error("mtime change must trigger reload")
	}
	if !stamped.NeedsReload(Stamp{ModTimeUnixNano: 123, Size: 457}) {
		t.Error("size change must trigger reload")
	}
}

func TestWithCompileCommands(t *testing.T) {
	base := host("/proj")
	cfg, err := Parse([]byte("[[root]]\nname = \"workspace\"\npath = \".\"\nincludes = [\"Core/Inc\"]\ndefines = [\"USE_HAL\"]\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cc, err := ParseCompileCommands([]byte(`[
  {"directory": ".", "file": "src/a.c", "arguments": ["cc", "-Iinc", "-isystem", "sys", "-DFOO", "-std=c11"]},
  {"directory": ".", "file": "src/b.c", "arguments": ["cc", "-Iinc", "-Iother", "-DFOO", "-DBAR"]}
]`), base)
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}

	if got, want := cc.AllIncludes(), []string{host("/proj/inc"), host("/proj/other"), host("/proj/sys")}; !reflect.DeepEqual(got, want) {
		t.Errorf("AllIncludes = %v, want %v", got, want)
	}
	if got, want := cc.AllDefines(), []string{"FOO", "BAR"}; !reflect.DeepEqual(got, want) {
		t.Errorf("AllDefines = %v, want %v", got, want)
	}

	out := cfg.WithCompileCommands(cc)
	if out == cfg {
		t.Fatal("WithCompileCommands returned the same pointer")
	}
	if cfg.CompileCommands != nil {
		t.Error("original config was mutated")
	}
	if got, want := cfg.Roots[0].Includes, []string{host("/proj/Core/Inc")}; !reflect.DeepEqual(got, want) {
		t.Errorf("original includes mutated: %v", got)
	}
	if got, want := cfg.Roots[0].Defines, []string{"USE_HAL"}; !reflect.DeepEqual(got, want) {
		t.Errorf("original defines mutated: %v", got)
	}
	if out.CompileCommands != cc {
		t.Error("compile database not attached")
	}
	wantIncludes := []string{
		host("/proj/Core/Inc"),
		host("/proj/inc"),
		host("/proj/other"),
		host("/proj/sys"),
	}
	if got := out.Roots[0].Includes; !reflect.DeepEqual(got, wantIncludes) {
		t.Errorf("merged includes = %v, want %v", got, wantIncludes)
	}
	wantDefines := []string{"USE_HAL", "FOO", "BAR"}
	if got := out.Roots[0].Defines; !reflect.DeepEqual(got, wantDefines) {
		t.Errorf("merged defines = %v, want %v", got, wantDefines)
	}

	f, ok := out.CompileFlagsFor(host("/proj/src/a.c"))
	if !ok || f.Std != "c11" || !reflect.DeepEqual(f.Defines, []string{"FOO"}) {
		t.Errorf("CompileFlagsFor(a.c) = %+v, %v", f, ok)
	}
	if f.Std != "c11" {
		t.Errorf("Std = %q, want c11", f.Std)
	}
	if f, ok := out.CompileFlagsFor(host("/proj/src/header.h")); !ok || f.Std != "c11" {
		t.Errorf("CompileFlagsFor(header) = %+v, %v; want directory fallback", f, ok)
	}
	if _, ok := out.CompileFlagsFor(host("/proj/other/header.h")); ok {
		t.Error("CompileFlagsFor(other header) matched unexpectedly")
	}

	cleared := out.WithCompileCommands(nil)
	if cleared.CompileCommands != nil {
		t.Error("WithCompileCommands(nil) did not clear database")
	}
	if _, ok := cleared.CompileFlagsFor(host("/proj/src/a.c")); ok {
		t.Error("CompileFlagsFor matched after clearing database")
	}
	if !reflect.DeepEqual(cleared.Roots[0].Includes, wantIncludes) {
		t.Errorf("clearing database altered includes: %v", cleared.Roots[0].Includes)
	}
}

func TestWithCompileCommandsNoWorkspaceRoot(t *testing.T) {
	base := host("/proj")
	cfg, err := Parse([]byte("[[root]]\nname = \"lib\"\npath = \"lib\"\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cc, err := ParseCompileCommands([]byte(`[{"directory":".","file":"lib/a.c","arguments":["cc","-DLIB"]}]`), base)
	if err != nil {
		t.Fatalf("ParseCompileCommands: %v", err)
	}
	out := cfg.WithCompileCommands(cc)
	if len(out.Roots) != 1 || out.Roots[0].Kind != model.RootLibrary {
		t.Fatalf("unexpected roots: %+v", out.Roots)
	}
	if len(out.Roots[0].Includes) != 0 || len(out.Roots[0].Defines) != 0 {
		t.Errorf("library root was modified: %+v", out.Roots[0])
	}
	if f, ok := out.CompileFlagsFor(host("/proj/lib/a.c")); !ok || !reflect.DeepEqual(f.Defines, []string{"LIB"}) {
		t.Errorf("CompileFlagsFor = %+v, %v", f, ok)
	}
}

func TestNilCompileCommandsMethods(t *testing.T) {
	var cc *CompileCommands
	if _, ok := cc.ForFile("a.c"); ok {
		t.Error("nil ForFile matched")
	}
	if _, ok := cc.ForDir("."); ok {
		t.Error("nil ForDir matched")
	}
	if _, ok := cc.Lookup("a.c"); ok {
		t.Error("nil Lookup matched")
	}
	if cc.AllIncludes() != nil || cc.AllDefines() != nil {
		t.Error("nil AllIncludes/AllDefines must return nil")
	}
}

func FuzzCompileCommands(f *testing.F) {
	f.Add([]byte(`[]`))
	f.Add([]byte(`[{"directory":".","file":"src/a.c","arguments":["cc","-Iinc","-DFOO","-std=c11"]}]`))
	f.Add([]byte(`[{"directory":"build","file":"../src/a.c","command":"cc -I\"inc dir\" -DNAME=1 -c ../src/a.c"}]`))
	f.Add([]byte(`[{"directory":"C:\\work\\proj","file":"Src\\A.C","arguments":["cc","-IInc"]}]`))
	f.Add([]byte(`[{`))
	f.Add([]byte(`[{"directory":".","file":"a.c","arguments":["cc","-I"]}]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		cc, err := ParseCompileCommands(data, host("/proj"))
		if err != nil {
			if cc != nil {
				t.Fatal("non-nil database with error")
			}
			return
		}
		if cc == nil {
			t.Fatal("nil database without error")
		}
		if cc.ByFile == nil || cc.ByDir == nil {
			t.Fatal("nil lookup map")
		}
		for key := range cc.ByFile {
			if key == "" {
				t.Fatal("empty ByFile key")
			}
		}
		for key := range cc.ByDir {
			if key == "" {
				t.Fatal("empty ByDir key")
			}
		}
		for _, e := range cc.Entries {
			if e.File == "" || e.Directory == "" {
				t.Fatalf("entry has empty path: %+v", e)
			}
			if _, ok := cc.ForFile(e.File); !ok {
				t.Fatalf("entry file %q not found in ByFile", e.File)
			}
			dir := slashDir(normalizeSlash(e.File))
			if _, ok := cc.ForDir(dir); !ok {
				t.Fatalf("entry directory %q not found in ByDir", dir)
			}
		}
	})
}
