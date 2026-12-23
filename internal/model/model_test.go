package model

import "testing"

func TestEvidenceSupportsNegativeClaim(t *testing.T) {
	cases := []struct {
		name string
		e    Evidence
		want bool
	}{
		{name: "resolved total", e: Evidence{Fidelity: FidelityResolved, Completeness: CompletenessScopeTotal}, want: true},
		{name: "indexed total", e: Evidence{Fidelity: FidelityIndexed, Completeness: CompletenessScopeTotal}, want: false},
		{name: "resolved partial", e: Evidence{Fidelity: FidelityResolved, Completeness: CompletenessScopePartial}, want: false},
		{name: "zero", e: Evidence{}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.e.SupportsNegativeClaim(); got != tc.want {
				t.Fatalf("SupportsNegativeClaim() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSpan(t *testing.T) {
	s := Span{Start: 2, End: 5}
	if !s.Valid() || s.Len() != 3 {
		t.Fatalf("unexpected span validity/len: %+v", s)
	}
	if !s.Contains(2) || !s.Contains(4) || s.Contains(5) || s.Contains(1) {
		t.Fatalf("unexpected Contains result")
	}
	if (Span{Start: 5, End: 2}).Valid() {
		t.Fatalf("inverted span must be invalid")
	}
}

func TestLowerOnlyWeakens(t *testing.T) {
	r := Result[string]{
		Value:      "x",
		Evidence:   Evidence{Fidelity: FidelityResolved, Completeness: CompletenessScopeTotal},
		Confidence: ConfidenceExact,
	}
	r.Lower(FidelitySyntactic, CompletenessScopePartial, ConfidenceHeuristic)
	if r.Evidence.Fidelity != FidelitySyntactic || r.Evidence.Completeness != CompletenessScopePartial || r.Confidence != ConfidenceHeuristic {
		t.Fatalf("Lower did not weaken: %+v", r)
	}
	if !r.Evidence.Lowered {
		t.Fatalf("Lowered flag not set")
	}
	r.Lower(FidelityResolved, CompletenessScopeTotal, ConfidenceExact)
	if r.Evidence.Fidelity != FidelitySyntactic || r.Confidence != ConfidenceHeuristic {
		t.Fatalf("Lower strengthened a result: %+v", r)
	}
}
