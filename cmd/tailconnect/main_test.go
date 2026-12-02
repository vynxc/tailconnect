package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadCodeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "code")
	for _, input := range []string{"abcd-efgh-jkmnp\n", "tailconnect://pair/ABCD-EFGH-JKMNP"} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := readCodeFile(path)
		if err != nil || got != "ABCDEFGHJKMNP" {
			t.Fatalf("got %q, %v", got, err)
		}
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCodeFile(path); err == nil {
		t.Fatal("accepted empty credential")
	}
}
