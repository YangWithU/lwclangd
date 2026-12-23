package config

import "testing"

func TestParseMacroTable(t *testing.T) {
	base := host("/proj")

	// No [macro_table] section: zero value = all namespaces enabled.
	cfg, err := Parse([]byte(""), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(cfg.MacroTable.Enable) != 0 || len(cfg.MacroTable.Disable) != 0 {
		t.Fatalf("default MacroTable = %+v, want zero", cfg.MacroTable)
	}

	// Disable one namespace.
	cfg, err = Parse([]byte("[macro_table]\ndisable = [\"linux\"]\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := cfg.MacroTable.Disable; len(got) != 1 || got[0] != "linux" {
		t.Fatalf("Disable = %v, want [linux]", got)
	}

	// Enable restricts namespaces.
	cfg, err = Parse([]byte("[macro_table]\nenable = [\"cmsis\", \"compiler\"]\n"), base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(cfg.MacroTable.Enable) != 2 {
		t.Fatalf("Enable = %v, want [cmsis compiler]", cfg.MacroTable.Enable)
	}

	// Unknown namespace fails validation.
	_, err = Parse([]byte("[macro_table]\ndisable = [\"nosuch\"]\n"), base)
	if err == nil {
		t.Fatal("unknown namespace must fail")
	}
	_, err = Parse([]byte("[macro_table]\nenable = [\"\"]\n"), base)
	if err == nil {
		t.Fatal("empty namespace must fail")
	}
}
