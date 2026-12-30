package main

import "testing"

func TestTermsGate(t *testing.T) {
	old := dataDir
	dataDir = t.TempDir()
	defer func() { dataDir = old }()

	if termsAgreed() {
		t.Fatal("没同意过不该返回已同意")
	}
	if err := agreeTerms(); err != nil {
		t.Fatal(err)
	}
	if !termsAgreed() {
		t.Fatal("同意后应记住")
	}
}
