package main

import (
	"os"
	"testing"
)

func TestMainExitsZeroOnVersion(t *testing.T) {
	origArgs := os.Args
	origExit := exitFunc
	defer func() {
		os.Args = origArgs
		exitFunc = origExit
	}()

	gotCode := -1
	exitFunc = func(code int) { gotCode = code }
	os.Args = []string{"knopher", "--version"}

	main()
	if gotCode != 0 {
		t.Fatalf("main() exit code = %d, want 0", gotCode)
	}
}
