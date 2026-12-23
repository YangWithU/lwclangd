package gotree

import "lwclangd/internal/parse"

// GrammarIdentityForTest exposes grammarIdentity to external package tests.
func GrammarIdentityForTest(lang parse.Lang) (version uint32, blobSHA, declaredSHA string, ok bool) {
	return grammarIdentity(lang)
}
