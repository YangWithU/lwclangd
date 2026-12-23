package gotree

import (
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

func TestGrammarFingerprint(t *testing.T) {
	const (
		wantCBlob   = "c331c6dd471e4cc3b50952149453f93bda7c589f1b735e9f0bd3259cb57d4146"
		wantCPPBlob = "4144887faa8ec2fe548ebd524bc77439e0c89a26eacfaa532f08f06bf9dc2469"
		wantVersion = uint32(15)
	)
	for _, tc := range []struct {
		lang parse.Lang
		blob string
	}{
		{lang: model.LangC, blob: wantCBlob},
		{lang: model.LangCPP, blob: wantCPPBlob},
	} {
		version, blob, declared, ok := grammarIdentity(tc.lang)
		if !ok {
			t.Fatalf("grammarIdentity(%v) failed", tc.lang)
		}
		if declared != tc.blob {
			t.Fatalf("%v declared blob SHA = %s, want %s", tc.lang, declared, tc.blob)
		}
		if blob != tc.blob {
			t.Fatalf("%v loaded blob SHA = %s, want %s", tc.lang, blob, tc.blob)
		}
		if version != wantVersion {
			t.Fatalf("%v grammar version = %d, want %d", tc.lang, version, wantVersion)
		}
	}
	if _, _, _, ok := grammarIdentity(model.LangUnknown); ok {
		t.Fatal("unknown language must not have a grammar identity")
	}
}
