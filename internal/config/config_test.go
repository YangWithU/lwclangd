package config

import (
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/bmatcuk/doublestar/v4"

	"lwclangd/internal/model"
)

func host(p string) string { return filepath.FromSlash(p) }

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg == nil {
		t.Fatal("Default() returned nil")
	}
	if cfg.AssumeUndefined {
		t.Error("AssumeUndefined = true, want false")
	}
	if cfg.ConfigDir != "." {
		t.Errorf("ConfigDir = %q, want %q", cfg.ConfigDir, ".")
	}
	if got, want := cfg.Index.Exclude, DefaultExclude(); !reflect.DeepEqual(got, want) {
		t.Errorf("Index.Exclude = %v, want %v", got, want)
	}
	if cfg.Index.CacheDir != "" {
		t.Errorf("Index.CacheDir = %q, want empty", cfg.Index.CacheDir)
	}
	if cfg.Index.Jobs != 0 {
		t.Errorf("Index.Jobs = %d, want 0", cfg.Index.Jobs)
	}
	if cfg.Index.LibraryMaxFiles != 50_000 {
		t.Errorf("Index.LibraryMaxFiles = %d, want 50000", cfg.Index.LibraryMaxFiles)
	}
	if cfg.Workspace.HeaderLanguage != HeaderLanguageAuto {
		t.Errorf("HeaderLanguage = %q, want auto", cfg.Workspace.HeaderLanguage)
	}
	if cfg.Workspace.Encoding != EncodingAuto {
		t.Errorf("Encoding = %q, want auto", cfg.Workspace.Encoding)
	}
	if cfg.Workspace.MemoryLimitMB != DefaultMemoryLimitMB {
		t.Errorf("MemoryLimitMB = %d, want %d", cfg.Workspace.MemoryLimitMB, DefaultMemoryLimitMB)
	}
	if len(cfg.Roots) != 1 {
		t.Fatalf("len(Roots) = %d, want 1", len(cfg.Roots))
	}
	want := model.Root{
		Name:        DefaultRootName,
		Path:        ".",
		Kind:        model.RootWorkspace,
		Priority:    DefaultWorkspacePriority,
		HeadersOnly: false,
	}
	if !reflect.DeepEqual(cfg.Roots[0], want) {
		t.Errorf("root = %+v, want %+v", cfg.Roots[0], want)
	}
	if cfg.CompileCommands != nil {
		t.Error("CompileCommands must be nil by default")
	}
	if cfg.Hover.Debug {
		t.Error("Hover.Debug = true, want false")
	}
	if cfg.Cache != (CacheConfig{AutoPrune: DefaultCacheAutoPrune, MaxAgeDays: DefaultCacheMaxAgeDays, MaxSizeMB: DefaultCacheMaxSizeMB}) {
		t.Errorf("Cache = %+v, want defaults", cfg.Cache)
	}
}

func TestDefaultExcludeFreshSlice(t *testing.T) {
	a := DefaultExclude()
	a[0] = "mutated"
	b := DefaultExclude()
	if b[0] != "build" {
		t.Fatalf("DefaultExclude returned shared state: %v", b)
	}
}

func TestParseDefaults(t *testing.T) {
	base := host("/work/proj")
	cfg, err := Parse([]byte("# empty config\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.AssumeUndefined {
		t.Error("AssumeUndefined = true, want false")
	}
	if cfg.ConfigDir != base {
		t.Errorf("ConfigDir = %q, want %q", cfg.ConfigDir, base)
	}
	if cfg.Hover.Debug {
		t.Error("Hover.Debug = true, want false by default")
	}
	if cfg.Cache.AutoPrune != DefaultCacheAutoPrune ||
		cfg.Cache.MaxAgeDays != DefaultCacheMaxAgeDays ||
		cfg.Cache.MaxSizeMB != DefaultCacheMaxSizeMB {
		t.Errorf("unexpected cache defaults: %+v", cfg.Cache)
	}
	if got, want := cfg.Index.Exclude, DefaultExclude(); !reflect.DeepEqual(got, want) {
		t.Errorf("Index.Exclude = %v, want %v", got, want)
	}
	if cfg.Index.CacheDir != "" {
		t.Errorf("Index.CacheDir = %q, want empty", cfg.Index.CacheDir)
	}
	if cfg.Index.Jobs != DefaultJobs {
		t.Errorf("Index.Jobs = %d, want %d", cfg.Index.Jobs, DefaultJobs)
	}
	if cfg.Index.LibraryMaxFiles != DefaultLibraryMaxFiles {
		t.Errorf("Index.LibraryMaxFiles = %d, want %d", cfg.Index.LibraryMaxFiles, DefaultLibraryMaxFiles)
	}
	if cfg.Workspace.HeaderLanguage != HeaderLanguageAuto ||
		cfg.Workspace.Encoding != EncodingAuto ||
		cfg.Workspace.MemoryLimitMB != DefaultMemoryLimitMB {
		t.Errorf("unexpected workspace defaults: %+v", cfg.Workspace)
	}
	if len(cfg.Roots) != 1 {
		t.Fatalf("len(Roots) = %d, want 1", len(cfg.Roots))
	}
	wantRoot := model.Root{
		Name:        DefaultRootName,
		Path:        base,
		Kind:        model.RootWorkspace,
		Priority:    DefaultWorkspacePriority,
		HeadersOnly: false,
	}
	if !reflect.DeepEqual(cfg.Roots[0], wantRoot) {
		t.Errorf("root = %+v, want %+v", cfg.Roots[0], wantRoot)
	}
}

func TestParseHoverConfig(t *testing.T) {
	base := host("/work/proj")
	cfg, err := Parse([]byte("[hover]\ndebug = true\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !cfg.Hover.Debug {
		t.Error("Hover.Debug = false, want true")
	}
	cfg, err = Parse([]byte("[hover]\ndebug = false\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Hover.Debug {
		t.Error("Hover.Debug = true, want false")
	}
	for _, input := range [][]byte{nil, []byte("# empty\n")} {
		cfg, err = Parse(input, base)
		if err != nil {
			t.Fatalf("Parse default: %v", err)
		}
		if cfg.Hover.Debug {
			t.Error("Hover.Debug default = true, want false")
		}
	}
}

func TestParseCacheConfig(t *testing.T) {
	base := host("/work/proj")
	cfg, err := Parse([]byte("[cache]\nauto_prune = false\nmax_age_days = 7\nmax_size_mb = 512\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Cache.AutoPrune {
		t.Error("Cache.AutoPrune = true, want false")
	}
	if cfg.Cache.MaxAgeDays != 7 || cfg.Cache.MaxSizeMB != 512 {
		t.Errorf("Cache = %+v, want 7/512", cfg.Cache)
	}

	// Explicit zero disables a dimension; an unset field keeps the default.
	cfg, err = Parse([]byte("[cache]\nmax_age_days = 0\nmax_size_mb = 0\n"), base)
	if err != nil {
		t.Fatalf("Parse zero: %v", err)
	}
	if !cfg.Cache.AutoPrune || cfg.Cache.MaxAgeDays != 0 || cfg.Cache.MaxSizeMB != 0 {
		t.Errorf("Cache = %+v, want auto_prune=true, max_age_days=0, max_size_mb=0", cfg.Cache)
	}

	// Partial [cache] keeps defaults for omitted fields.
	cfg, err = Parse([]byte("[cache]\nauto_prune = false\n"), base)
	if err != nil {
		t.Fatalf("Parse partial: %v", err)
	}
	if cfg.Cache.AutoPrune || cfg.Cache.MaxAgeDays != DefaultCacheMaxAgeDays || cfg.Cache.MaxSizeMB != DefaultCacheMaxSizeMB {
		t.Errorf("Cache = %+v, want only auto_prune overridden", cfg.Cache)
	}
}

func TestParseEmptyBaseDir(t *testing.T) {
	cfg, err := Parse(nil, "")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.ConfigDir != "." {
		t.Errorf("ConfigDir = %q, want %q", cfg.ConfigDir, ".")
	}
	if cfg.Roots[0].Path != "." {
		t.Errorf("root path = %q, want %q", cfg.Roots[0].Path, ".")
	}
}

func TestParseAppendixC(t *testing.T) {
	base := host("/work/proj")
	data := `
assume_undefined = true

[index]
cache_dir = ".cache/lwclangd"
exclude = ["build", "out/**"]

[[root]]
name = "workspace"
path = "."
includes = ["Core/Inc", "Drivers/**/Inc"]
defines = ["USE_HAL_DRIVER"]
headers_only = false
priority = 1

[[root]]
name = "cmsis-f4"
path = "C:/STM32Cube/CMSIS"
includes = ["Device/Include", "Include"]
defines = ["STM32F407xx"]
headers_only = true
priority = 10

[workspace]
header_language = "cpp"
encoding = "gbk"
memory_limit_mb = 512
`
	cfg, err := Parse([]byte(data), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !cfg.AssumeUndefined {
		t.Error("AssumeUndefined = false, want true")
	}
	if cfg.ConfigDir != base {
		t.Errorf("ConfigDir = %q, want %q", cfg.ConfigDir, base)
	}
	if got, want := cfg.Index.CacheDir, host("/work/proj/.cache/lwclangd"); got != want {
		t.Errorf("CacheDir = %q, want %q", got, want)
	}
	if got, want := cfg.Index.Exclude, []string{"build", "out/**"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Exclude = %v, want %v", got, want)
	}
	if cfg.Workspace.HeaderLanguage != HeaderLanguageCPP {
		t.Errorf("HeaderLanguage = %q, want cpp", cfg.Workspace.HeaderLanguage)
	}
	if cfg.Workspace.Encoding != EncodingGBK {
		t.Errorf("Encoding = %q, want gbk", cfg.Workspace.Encoding)
	}
	if cfg.Workspace.MemoryLimitMB != 512 {
		t.Errorf("MemoryLimitMB = %d, want 512", cfg.Workspace.MemoryLimitMB)
	}
	if len(cfg.Roots) != 2 {
		t.Fatalf("len(Roots) = %d, want 2", len(cfg.Roots))
	}
	wantWS := model.Root{
		Name:        "workspace",
		Path:        base,
		Kind:        model.RootWorkspace,
		Priority:    1,
		Includes:    []string{host("/work/proj/Core/Inc"), host("/work/proj/Drivers/**/Inc")},
		Defines:     []string{"USE_HAL_DRIVER"},
		HeadersOnly: false,
	}
	if !reflect.DeepEqual(cfg.Roots[0], wantWS) {
		t.Errorf("workspace root = %+v, want %+v", cfg.Roots[0], wantWS)
	}
	wantLib := model.Root{
		Name:        "cmsis-f4",
		Path:        host("C:/STM32Cube/CMSIS"),
		Kind:        model.RootLibrary,
		Priority:    10,
		Includes:    []string{host("C:/STM32Cube/CMSIS/Device/Include"), host("C:/STM32Cube/CMSIS/Include")},
		Defines:     []string{"STM32F407xx"},
		HeadersOnly: true,
	}
	if !reflect.DeepEqual(cfg.Roots[1], wantLib) {
		t.Errorf("library root = %+v, want %+v", cfg.Roots[1], wantLib)
	}
}

func TestRootKindInference(t *testing.T) {
	base := host("/work/proj")
	cases := []struct {
		name string
		toml string
		want []model.RootKind
	}{
		{
			name: "dot path is workspace",
			toml: "[[root]]\nname = \"src\"\npath = \".\"\n",
			want: []model.RootKind{model.RootWorkspace},
		},
		{
			name: "path resolving to base is workspace",
			toml: "[[root]]\nname = \"src\"\npath = \"sub/..\"\n",
			want: []model.RootKind{model.RootWorkspace},
		},
		{
			name: "name workspace is workspace",
			toml: "[[root]]\nname = \"workspace\"\npath = \"other\"\n",
			want: []model.RootKind{model.RootWorkspace},
		},
		{
			name: "other path is library",
			toml: "[[root]]\nname = \"sdk\"\npath = \"libs/sdk\"\n",
			want: []model.RootKind{model.RootLibrary},
		},
		{
			name: "explicit library overrides dot path",
			toml: "[[root]]\nname = \"lib\"\npath = \".\"\nkind = \"library\"\n",
			want: []model.RootKind{model.RootLibrary},
		},
		{
			name: "explicit workspace overrides other path",
			toml: "[[root]]\nname = \"main\"\npath = \"other\"\nkind = \"workspace\"\n",
			want: []model.RootKind{model.RootWorkspace},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.toml), base)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got := make([]model.RootKind, len(cfg.Roots))
			for i, r := range cfg.Roots {
				got[i] = r.Kind
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("kinds = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRootDefaultsAndOverrides(t *testing.T) {
	base := host("/work/proj")
	cases := []struct {
		name        string
		toml        string
		wantKind    model.RootKind
		wantHeaders bool
		wantPrio    int
	}{
		{
			name:        "library defaults",
			toml:        "[[root]]\nname = \"sdk\"\npath = \"sdk\"\n",
			wantKind:    model.RootLibrary,
			wantHeaders: true,
			wantPrio:    DefaultLibraryPriority,
		},
		{
			name:        "library overrides",
			toml:        "[[root]]\nname = \"sdk\"\npath = \"sdk\"\nheaders_only = false\npriority = 5\n",
			wantKind:    model.RootLibrary,
			wantHeaders: false,
			wantPrio:    5,
		},
		{
			name:        "workspace defaults",
			toml:        "[[root]]\nname = \"main\"\npath = \".\"\n",
			wantKind:    model.RootWorkspace,
			wantHeaders: false,
			wantPrio:    DefaultWorkspacePriority,
		},
		{
			name:        "workspace explicit false",
			toml:        "[[root]]\nname = \"main\"\npath = \".\"\nheaders_only = false\npriority = 7\n",
			wantKind:    model.RootWorkspace,
			wantHeaders: false,
			wantPrio:    7,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.toml), base)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			r := cfg.Roots[0]
			if r.Kind != tc.wantKind {
				t.Errorf("Kind = %v, want %v", r.Kind, tc.wantKind)
			}
			if r.HeadersOnly != tc.wantHeaders {
				t.Errorf("HeadersOnly = %v, want %v", r.HeadersOnly, tc.wantHeaders)
			}
			if r.Priority != tc.wantPrio {
				t.Errorf("Priority = %d, want %d", r.Priority, tc.wantPrio)
			}
		})
	}
}

func TestParseExcludeOverride(t *testing.T) {
	base := host("/proj")
	cfg, err := Parse([]byte("[index]\nexclude = []\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(cfg.Index.Exclude) != 0 {
		t.Fatalf("Exclude = %v, want empty", cfg.Index.Exclude)
	}

	cfg, err = Parse([]byte("[index]\nexclude = [\"out\\\\**\", \"tmp\"]\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got, want := cfg.Index.Exclude, []string{"out/**", "tmp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Exclude = %v, want %v", got, want)
	}
}

func TestParseNormalization(t *testing.T) {
	base := host("/proj")
	data := `
[[root]]
name = "lib"
path = "lib"
encoding = "GBK"
extensions = ["h", ".H", "c++", ".cpp"]

[workspace]
header_language = "CPP"
encoding = "UTF-8"
`
	cfg, err := Parse([]byte(data), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := cfg.Roots[0]
	if r.Encoding != "gbk" {
		t.Errorf("root encoding = %q, want gbk", r.Encoding)
	}
	if got, want := r.Extensions, []string{".h", ".c++", ".cpp"}; !reflect.DeepEqual(got, want) {
		t.Errorf("extensions = %v, want %v", got, want)
	}
	if cfg.Workspace.HeaderLanguage != HeaderLanguageCPP {
		t.Errorf("header_language = %q, want cpp", cfg.Workspace.HeaderLanguage)
	}
	if cfg.Workspace.Encoding != EncodingUTF8 {
		t.Errorf("encoding = %q, want utf-8", cfg.Workspace.Encoding)
	}
}

func TestParsePaths(t *testing.T) {
	t.Run("windows base and paths", func(t *testing.T) {
		base := `C:\work\proj`
		data := `
[index]
cache_dir = "cache"

[[root]]
name = "workspace"
path = "src"
includes = ["Inc", "Drivers\\**\\Inc", "D:/SDK/Include"]

[[root]]
name = "unc"
path = "\\\\server\\share\\sdk"
includes = ["Include"]
`
		cfg, err := Parse([]byte(data), base)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if got, want := cfg.ConfigDir, host("C:/work/proj"); got != want {
			t.Errorf("ConfigDir = %q, want %q", got, want)
		}
		if got, want := cfg.Index.CacheDir, host("C:/work/proj/cache"); got != want {
			t.Errorf("CacheDir = %q, want %q", got, want)
		}
		ws := cfg.Roots[0]
		if got, want := ws.Path, host("C:/work/proj/src"); got != want {
			t.Errorf("ws path = %q, want %q", got, want)
		}
		wantIncludes := []string{
			host("C:/work/proj/src/Inc"),
			host("C:/work/proj/src/Drivers/**/Inc"),
			host("D:/SDK/Include"),
		}
		if !reflect.DeepEqual(ws.Includes, wantIncludes) {
			t.Errorf("ws includes = %v, want %v", ws.Includes, wantIncludes)
		}
		unc := cfg.Roots[1]
		if got, want := unc.Path, host("//server/share/sdk"); got != want {
			t.Errorf("unc path = %q, want %q", got, want)
		}
		if got, want := unc.Includes, []string{host("//server/share/sdk/Include")}; !reflect.DeepEqual(got, want) {
			t.Errorf("unc includes = %v, want %v", got, want)
		}
	})

	t.Run("unix base and parent path", func(t *testing.T) {
		cfg, err := Parse([]byte("[[root]]\nname = \"lib\"\npath = \"../shared\"\n"), "/home/user/proj")
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if got, want := cfg.Roots[0].Path, host("/home/user/shared"); got != want {
			t.Errorf("path = %q, want %q", got, want)
		}
	})

	t.Run("root base join", func(t *testing.T) {
		cfg, err := Parse([]byte("[[root]]\nname = \"lib\"\npath = \"src\"\n"), "/")
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if got, want := cfg.Roots[0].Path, host("/src"); got != want {
			t.Errorf("path = %q, want %q", got, want)
		}
	})
}

func TestParseIndexJobsAndLibraryMaxFiles(t *testing.T) {
	cpu := runtime.NumCPU()
	cases := []struct {
		name        string
		toml        string
		wantJobs    int
		wantMaxFile int
	}{
		{name: "defaults", toml: "", wantJobs: DefaultJobs, wantMaxFile: DefaultLibraryMaxFiles},
		{name: "zero", toml: "[index]\njobs = 0\nlibrary_max_files = 0\n", wantJobs: 0, wantMaxFile: 0},
		{
			name:        "upper bounds",
			toml:        "[index]\njobs = " + strconv.Itoa(cpu) + "\nlibrary_max_files = 12345\n",
			wantJobs:    cpu,
			wantMaxFile: 12345,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.toml), ".")
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if cfg.Index.Jobs != tc.wantJobs {
				t.Errorf("Jobs = %d, want %d", cfg.Index.Jobs, tc.wantJobs)
			}
			if cfg.Index.LibraryMaxFiles != tc.wantMaxFile {
				t.Errorf("LibraryMaxFiles = %d, want %d", cfg.Index.LibraryMaxFiles, tc.wantMaxFile)
			}
		})
	}

	errorCases := []struct {
		name string
		toml string
		want string
	}{
		{name: "negative jobs", toml: "[index]\njobs = -1\n", want: "index.jobs"},
		{name: "jobs above numcpu", toml: "[index]\njobs = " + strconv.Itoa(cpu+1) + "\n", want: "index.jobs"},
		{name: "negative library max", toml: "[index]\nlibrary_max_files = -1\n", want: "index.library_max_files"},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.toml), ".")
			if err == nil {
				t.Fatalf("Parse succeeded, want error containing %q", tc.want)
			}
			if cfg != nil {
				t.Fatalf("Parse returned config with error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestEffectiveJobs(t *testing.T) {
	cases := []struct {
		jobs, cpu, want int
	}{
		{jobs: 0, cpu: 4, want: 3},
		{jobs: 0, cpu: 2, want: 1},
		{jobs: 0, cpu: 1, want: 1},
		{jobs: 0, cpu: 0, want: 1},
		{jobs: 1, cpu: 4, want: 1},
		{jobs: 4, cpu: 4, want: 4},
	}
	for _, tc := range cases {
		if got := EffectiveJobs(tc.jobs, tc.cpu); got != tc.want {
			t.Errorf("EffectiveJobs(%d, %d) = %d, want %d", tc.jobs, tc.cpu, got, tc.want)
		}
	}
	cfg := Default()
	cfg.Index.Jobs = 0
	if got, want := cfg.Index.EffectiveJobs(), EffectiveJobs(0, runtime.NumCPU()); got != want {
		t.Errorf("Index.EffectiveJobs() = %d, want %d", got, want)
	}
}

func TestParseErrors(t *testing.T) {
	base := host("/proj")
	cases := []struct {
		name string
		toml string
		want string
	}{
		{name: "invalid toml", toml: "[index", want: "parse toml"},
		{name: "wrong type", toml: "[workspace]\nmemory_limit_mb = \"big\"\n", want: "parse toml"},
		{name: "unknown top level", toml: "foo = 1\n", want: "unknown key(s): foo"},
		{name: "unknown index key", toml: "[index]\nfoo = 1\n", want: "unknown key(s): index.foo"},
		{name: "unknown workspace key", toml: "[workspace]\nfoo = 1\n", want: "unknown key(s): workspace.foo"},
		{name: "unknown hover key", toml: "[hover]\nverbose = true\n", want: "unknown key(s): hover.verbose"},
		{name: "unknown root key", toml: "[[root]]\nname = \"w\"\npath = \".\"\nbogus = 1\n", want: "root.bogus"},
		{name: "missing root name", toml: "[[root]]\npath = \".\"\n", want: "root[0]: missing name"},
		{name: "blank root name", toml: "[[root]]\nname = \"  \"\npath = \".\"\n", want: "missing name"},
		{name: "missing root path", toml: "[[root]]\nname = \"w\"\n", want: "missing path"},
		{name: "duplicate root names", toml: "[[root]]\nname = \"a\"\npath = \"x\"\n[[root]]\nname = \"a\"\npath = \"y\"\n", want: "duplicate root name"},
		{name: "invalid kind", toml: "[[root]]\nname = \"a\"\npath = \"x\"\nkind = \"module\"\n", want: "invalid kind"},
		{name: "workspace headers_only true", toml: "[[root]]\nname = \"workspace\"\npath = \".\"\nheaders_only = true\n", want: "headers_only must be false"},
		{name: "priority zero", toml: "[[root]]\nname = \"a\"\npath = \"x\"\npriority = 0\n", want: "priority must be > 0"},
		{name: "priority negative", toml: "[[root]]\nname = \"a\"\npath = \"x\"\npriority = -2\n", want: "priority must be > 0"},
		{name: "invalid header language", toml: "[workspace]\nheader_language = \"rust\"\n", want: "workspace.header_language"},
		{name: "empty header language", toml: "[workspace]\nheader_language = \"\"\n", want: "workspace.header_language"},
		{name: "invalid workspace encoding", toml: "[workspace]\nencoding = \"latin1\"\n", want: "workspace.encoding"},
		{name: "empty workspace encoding", toml: "[workspace]\nencoding = \"\"\n", want: "workspace.encoding"},
		{name: "invalid root encoding", toml: "[[root]]\nname = \"lib\"\npath = \"lib\"\nencoding = \"latin1\"\n", want: `root[0] "lib": encoding`},
		{name: "memory limit zero", toml: "[workspace]\nmemory_limit_mb = 0\n", want: "memory_limit_mb: must be > 0"},
		{name: "memory limit negative", toml: "[workspace]\nmemory_limit_mb = -1\n", want: "memory_limit_mb: must be > 0"},
		{name: "unknown cache key", toml: "[cache]\nfoo = 1\n", want: "unknown key(s): cache.foo"},
		{name: "cache max age negative", toml: "[cache]\nmax_age_days = -1\n", want: "cache.max_age_days"},
		{name: "cache max size negative", toml: "[cache]\nmax_size_mb = -2\n", want: "cache.max_size_mb"},
		{name: "invalid exclude glob", toml: "[index]\nexclude = [\"ok\", \"[abc\"]\n", want: "index.exclude[1]: invalid glob"},
		{name: "empty exclude glob", toml: "[index]\nexclude = [\"\"]\n", want: "index.exclude[0]: empty glob"},
		{name: "invalid include glob", toml: "[[root]]\nname = \"lib\"\npath = \"lib\"\nincludes = [\"a[\"]\n", want: "includes[0]: invalid glob"},
		{name: "empty include", toml: "[[root]]\nname = \"lib\"\npath = \"lib\"\nincludes = [\"\"]\n", want: "includes[0]: empty path"},
		{name: "empty define", toml: "[[root]]\nname = \"lib\"\npath = \"lib\"\ndefines = [\"\"]\n", want: "defines[0]: empty define"},
		{name: "define with whitespace", toml: "[[root]]\nname = \"lib\"\npath = \"lib\"\ndefines = [\"A B\"]\n", want: "contains whitespace"},
		{name: "empty extension", toml: "[[root]]\nname = \"lib\"\npath = \"lib\"\nextensions = [\"\"]\n", want: "extensions[0]"},
		{name: "extension with separator", toml: "[[root]]\nname = \"lib\"\npath = \"lib\"\nextensions = [\"a/b\"]\n", want: "invalid extension"},
		{name: "dot extension", toml: "[[root]]\nname = \"lib\"\npath = \"lib\"\nextensions = [\".\"]\n", want: "invalid extension"},
		{name: "drive relative root path", toml: "[[root]]\nname = \"lib\"\npath = \"C:lib\"\n", want: "drive-relative path"},
		{name: "drive relative cache dir", toml: "[index]\ncache_dir = \"C:cache\"\n", want: "index.cache_dir"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.toml), base)
			if err == nil {
				t.Fatalf("Parse succeeded, want error containing %q", tc.want)
			}
			if cfg != nil {
				t.Errorf("Parse returned non-nil config with error")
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

func TestResolveSlashHelpers(t *testing.T) {
	cases := []struct {
		name    string
		base    string
		p       string
		want    string
		wantErr bool
	}{
		{name: "relative", base: "/a/b", p: "c", want: "/a/b/c"},
		{name: "dotdot", base: "/a/b", p: "../c", want: "/a/c"},
		{name: "absolute", base: "/a/b", p: "/x", want: "/x"},
		{name: "windows absolute", base: "/a/b", p: `C:\x\y`, want: "C:/x/y"},
		{name: "windows clean keeps drive root", base: "/a", p: "C:/../x", want: "C:/x"},
		{name: "unc", base: "/a", p: `\\server\share\dir\..\inc`, want: "//server/share/inc"},
		{name: "root base", base: "/", p: "src", want: "/src"},
		{name: "drive relative", base: "/a", p: "C:x", wantErr: true},
		{name: "empty", base: "/a", p: "", wantErr: true},
		{name: "windows base relative", base: `C:\work\proj`, p: "src", want: "C:/work/proj/src"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveSlash(tc.base, tc.p)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("resolveSlash(%q, %q) = %q, want error", tc.base, tc.p, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveSlash(%q, %q): %v", tc.base, tc.p, err)
			}
			if got != tc.want {
				t.Fatalf("resolveSlash(%q, %q) = %q, want %q", tc.base, tc.p, got, tc.want)
			}
		})
	}
}

func TestPathKey(t *testing.T) {
	// POSIX-style paths fold case only on Windows hosts (D27/D52: path_key is
	// case-insensitive on Windows, case-sensitive on Linux); Windows-style
	// drive/UNC paths always fold.
	wantPOSIX := "/Home/User/Proj"
	if runtime.GOOS == "windows" {
		wantPOSIX = "/home/user/proj"
	}
	cases := []struct {
		in   string
		want string
	}{
		{in: "/Home/User/Proj", want: wantPOSIX},
		{in: `C:\Work\Proj\A.C`, want: "c:/work/proj/a.c"},
		{in: "C:/Work/Proj/A.C", want: "c:/work/proj/a.c"},
		{in: `\\Server\Share\Inc`, want: "//server/share/inc"},
	}
	for _, tc := range cases {
		if got := pathKey(tc.in); got != tc.want {
			t.Errorf("pathKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(""))
	f.Add([]byte("assume_undefined = true\n[index]\nexclude = [\"build\"]\n[[root]]\nname = \"workspace\"\npath = \".\"\nincludes = [\"Inc\"]\ndefines = [\"FOO=1\"]\n[workspace]\nheader_language = \"c\"\nencoding = \"utf-8\"\nmemory_limit_mb = 100\n"))
	f.Add([]byte("[[root]]\nname = \"lib\"\npath = \"C:/sdk\"\nkind = \"library\"\nheaders_only = false\npriority = 3\n"))
	f.Add([]byte("not toml [["))
	f.Fuzz(func(t *testing.T, data []byte) {
		cfg, err := Parse(data, host("/work/proj"))
		if err != nil {
			if cfg != nil {
				t.Fatal("non-nil config with error")
			}
			return
		}
		if cfg == nil {
			t.Fatal("nil config without error")
		}
		if len(cfg.Roots) == 0 {
			t.Fatal("no roots")
		}
		if cfg.Workspace.MemoryLimitMB <= 0 {
			t.Fatalf("memory limit = %d", cfg.Workspace.MemoryLimitMB)
		}
		if cfg.Workspace.HeaderLanguage != HeaderLanguageAuto &&
			cfg.Workspace.HeaderLanguage != HeaderLanguageC &&
			cfg.Workspace.HeaderLanguage != HeaderLanguageCPP {
			t.Fatalf("invalid header language %q", cfg.Workspace.HeaderLanguage)
		}
		switch cfg.Workspace.Encoding {
		case EncodingAuto, EncodingUTF8, EncodingGBK, EncodingGB18030, EncodingUTF16LE, EncodingUTF16BE:
		default:
			t.Fatalf("invalid workspace encoding %q", cfg.Workspace.Encoding)
		}
		for _, pat := range cfg.Index.Exclude {
			if pat == "" || !doublestar.ValidatePattern(pat) {
				t.Fatalf("invalid exclude glob %q", pat)
			}
		}
		names := make(map[string]bool, len(cfg.Roots))
		for i, r := range cfg.Roots {
			if r.Name == "" || r.Path == "" {
				t.Fatalf("root[%d] has empty name or path: %+v", i, r)
			}
			if names[r.Name] {
				t.Fatalf("duplicate root name %q", r.Name)
			}
			names[r.Name] = true
			if r.Priority <= 0 {
				t.Fatalf("root[%d] priority = %d", i, r.Priority)
			}
			if r.Kind == model.RootWorkspace && r.HeadersOnly {
				t.Fatalf("workspace root %q is headers_only", r.Name)
			}
		}
	})
}
